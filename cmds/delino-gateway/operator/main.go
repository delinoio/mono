// SPDX-License-Identifier: Apache-2.0

// Package operator shares Gateway management and login handling between the CLIs.
package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	console "github.com/delinoio/mono/apps/gateway"
	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	gateway "github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/store"
)

var version = "dev"

const help = `Delino Gateway
  delino-gateway init [DIR] [--image REF] [--port PORT] [--dry-run]
  delino-gateway serve
  delino-gateway bootstrap EMAIL
  delino-gateway login EMAIL [--save]
  delino-gateway login --token --save
  delino-gateway whoami
  delino-gateway logout
  delino-gateway rpc ACTION [--input FILE|-]
  delino-gateway actions [ACTION]
  delino-gateway setup claude-code|codex|opencode --model ALIAS | --undo
  delino-gateway account connect SERVICE --name NAME --pool POOL [--cloud]
  delino-gateway account list|status|reconnect|remove [NAME] [--cloud]
  delino-gateway account help
  delino-gateway mcp [--allow read|configure|manage] [--cloud]
  delino-gateway mcp install claude-code|codex|opencode [--allow LEVEL] [--cloud] [--dry-run] | --undo
  delino-gateway skill
  delino-gateway skill install claude-code|codex|opencode [--dry-run] | --undo
  delino-gateway cloud login [--save]
  delino-gateway cloud login --token --save
  delino-gateway cloud whoami
  delino-gateway cloud logout
  delino-gateway cloud rpc ACTION [--input FILE|-]
  delino-gateway cloud register NAME
  delino-gateway cloud list
  delino-gateway cloud get ID [BEFORE_UNIX]
  delino-gateway cloud publish ID EXPECTED_VERSION --input FILE|-
  delino-gateway cloud rotate ID
  delino-gateway cloud revoke ID
  delino-gateway version

Options: --json, --url URL, --workspace ID
Account commands read a provider key from DELINO_GATEWAY_PROVIDER_KEY, stdin or a local page.
Use DELINO_GATEWAY_PASSWORD or pipe a password for bootstrap and login.
Add --save to keep a login in the OS keychain, or in a private file if there is no keychain.
Use --token to read a service token from stdin instead of signing in.
RPC reads DELINO_GATEWAY_TOKEN, DELINO_GATEWAY_WORKSPACE and DELINO_GATEWAY_URL.
These variables take precedence over a saved login.
Cloud uses DELINO_GATEWAY_CLOUD_TOKEN and https://gateway.api.delino.io.
Set DELINO_GATEWAY_LOGTO_ENDPOINT and DELINO_GATEWAY_LOGTO_APP_ID for cloud login.
Set DELINO_GATEWAY_CLOUD_ORGANIZATION_ID to your organization UUID to use Cloud with your own sign-in.
Input defaults to {}. Use --input - for a JSON object on stdin.
`

type options struct {
	json                  bool
	save, token           bool
	url, workspace, input string
	args                  []string
	// flags holds the explicit choices, without defaults and variables.
	flags login.Request
}

// globalOption lists the options that every command shares. A command that
// parses its own options gets the others.
func globalOption(arg string) bool {
	return slices.Contains([]string{"--json", "--save", "--token", "--input", "--url", "--workspace", "-h", "--help", "--version"}, arg)
}

func parse(args []string) (options, error) {
	var o options
	var info string
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if len(o.args) > 0 && (o.args[0] == "setup" && setupOption(arg) || slices.Contains([]string{"account", "mcp", "skill"}, o.args[0]) && !globalOption(arg)) {
			o.args = append(o.args, arg)
			continue
		}
		switch arg {
		case "--json":
			o.json = true
		case "--save":
			o.save = true
		case "--token":
			o.token = true
		case "--input", "--url", "--workspace":
			if len(args) == 0 || args[0] == "" {
				return o, errors.New("missing option value")
			}
			switch arg {
			case "--input":
				o.input = args[0]
			case "--url":
				o.url = args[0]
			case "--workspace":
				o.workspace = args[0]
			}
			args = args[1:]
		case "-h", "--help", "--version":
			name := strings.TrimLeft(arg, "-")
			if len(o.args) == 0 {
				o.args = append(o.args, name)
			} else if info == "" {
				info = name
			}
		default:
			// init parses its own options.
			if strings.HasPrefix(arg, "-") && !(len(o.args) > 0 && o.args[0] == "init") {
				return o, errors.New("unknown option. Run delino-gateway help")
			}
			o.args = append(o.args, arg)
		}
	}
	// A help or version flag after a command asks only for information. It
	// replaces the command so that no operand or option reaches it.
	if info != "" {
		o.args, o.input, o.save, o.token = []string{info}, "", false, false
	}
	o.flags = login.Request{Kind: login.Installation, URL: o.url, Workspace: o.workspace}
	if len(o.args) > 0 && o.args[0] == "cloud" {
		o.flags.Kind = login.Cloud
		if o.url == "" {
			o.url = cloudResource
		}
	} else {
		if o.url == "" {
			o.url = os.Getenv("DELINO_GATEWAY_URL")
		}
		if o.url == "" {
			o.url = "http://127.0.0.1:8080"
		}
		if o.workspace == "" {
			o.workspace = os.Getenv("DELINO_GATEWAY_WORKSPACE")
		}
	}
	return o, nil
}

// Main runs the operator command with its release version.
func Main(release string) {
	version = release
	o, err := parse(os.Args[1:])
	ctx := context.Background()
	var stop context.CancelFunc
	if len(o.args) > 0 && slices.Contains([]string{"serve", "account", "mcp"}, o.args[0]) {
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
	}
	if err == nil {
		err = run(ctx, o, os.Stdin, os.Stdout, gateway.Bootstrap)
	}
	if err != nil {
		message := "command failed"
		attrs := []any{"reason", err.Error()}
		var rpcErr *rpcFailure
		if errors.As(err, &rpcErr) {
			attrs = append(attrs, rpcErr.attrs()...)
		}
		var refused *connect.Problem
		if errors.As(err, &refused) {
			attrs = append(attrs, "code", refused.Code)
			if refused.RequestID != "" {
				attrs = append(attrs, "request_id", refused.RequestID)
			}
			if refused.Field != "" {
				attrs = append(attrs, "field", refused.Field)
			}
		}
		var handler slog.Handler = slog.NewTextHandler(os.Stderr, nil)
		if o.json {
			handler = slog.NewJSONHandler(os.Stderr, nil)
		} else if terminal(os.Stderr) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" {
			fmt.Fprint(os.Stderr, "\x1b[31mError\x1b[0m ")
		}
		slog.New(handler).Error(message, attrs...)
		var interrupted *login.RefreshInterrupted
		if errors.As(err, &interrupted) {
			if stop != nil {
				stop()
			}
			sig := interrupted.Signal
			if self, err := os.FindProcess(os.Getpid()); err == nil && !signal.Ignored(sig) && self.Signal(sig) == nil {
				// The kernel can deliver a self-signal after Signal returns.
				// Bound the wait in case the signal cannot terminate this process.
				time.Sleep(time.Second)
			}
		}
		os.Exit(1)
	}
}

type bootstrapFunc func(context.Context, string, string) (any, error)

func run(ctx context.Context, o options, in io.Reader, out io.Writer, bootstrap bootstrapFunc) error {
	if len(o.args) == 0 {
		o.args = []string{"help"}
	}
	command := o.args[0]
	if command == "cloud" {
		return o.cloud(ctx, in, out, os.Stderr)
	}
	if (o.save || o.token) && command != "login" {
		return errSaveUsage
	}
	if command != "rpc" && o.input != "" {
		return errors.New("--input works only with rpc and cloud publish")
	}
	var result any
	switch {
	case (command == "help" || command == "h") && len(o.args) == 1:
		_, err := io.WriteString(out, help)
		return err
	case command == "version" && len(o.args) == 1:
		result = map[string]string{"Version": version}
	case command == "init":
		return o.initialize(out)
	case command == "serve" && len(o.args) == 1:
		if err := gateway.Serve(ctx, console.Handler()); err != nil && !errors.Is(err, context.Canceled) {
			if errors.Is(err, store.ErrLegacyState) {
				return store.ErrLegacyState
			}
			return errors.New("gateway failed. Check the installation settings, database and listener")
		}
		return nil
	case command == "login" && (o.save || o.token):
		return o.saveLogin(ctx, in, out, os.Stderr)
	case command == "whoami" && len(o.args) == 1:
		return o.whoami(ctx, out)
	case command == "logout" && len(o.args) == 1:
		return o.logout(ctx, out, os.Stderr)
	case (command == "bootstrap" || command == "login") && len(o.args) == 2:
		email := o.args[1]
		password, err := readPassword(in)
		if err != nil {
			return err
		}
		if command == "bootstrap" {
			result, err = bootstrap(ctx, email, password)
			if errors.Is(err, store.ErrLegacyState) {
				return store.ErrLegacyState
			}
			if err != nil {
				return errors.New("bootstrap failed. Check installation settings and password requirements. If an owner exists, use login")
			}
		} else {
			input, _ := json.Marshal(map[string]string{"Email": email, "Password": password})
			return o.execute(ctx, out, "login", input)
		}
	case command == "rpc" && len(o.args) == 2:
		input, err := readInput(o.input, in)
		if err != nil {
			return err
		}
		return o.execute(ctx, out, o.args[1], input)
	case command == "actions" && len(o.args) <= 2:
		return o.actions(ctx, out)
	case command == "setup":
		return o.setup(ctx, in, out)
	case command == "account":
		return o.account(ctx, in, out, os.Stderr)
	case command == "mcp":
		return o.mcp(ctx, in, out)
	case command == "skill":
		return o.skill(out)
	default:
		return errors.New("invalid command or argument count. Run delino-gateway help")
	}
	b, err := json.Marshal(result)
	if err != nil {
		return errors.New("could not encode result")
	}
	return o.display(out, b)
}

func terminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func readPassword(in io.Reader) (string, error) {
	password := os.Getenv("DELINO_GATEWAY_PASSWORD")
	if password == "" {
		if f, ok := in.(*os.File); ok && terminal(f) {
			return "", errors.New("pipe a password or set DELINO_GATEWAY_PASSWORD to avoid terminal echo")
		}
		b, err := io.ReadAll(io.LimitReader(in, 4097))
		if err != nil || len(b) > 4096 {
			return "", errors.New("could not read one password line of up to 4096 bytes")
		}
		password = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	}
	if password == "" || !utf8.ValidString(password) || strings.ContainsAny(password, "\r\n") {
		return "", errors.New("supply exactly one nonempty password line")
	}
	return password, nil
}

func readInput(path string, in io.Reader) ([]byte, error) {
	if path == "" {
		return []byte("{}"), nil
	}
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return nil, errors.New("cannot open input file")
		}
		defer f.Close()
		in = f
	}
	b, err := io.ReadAll(io.LimitReader(in, inputLimit+1))
	if len(b) > inputLimit {
		return nil, &rpcFailure{code: "resource_exhausted", requestID: "unavailable", reason: "the input is larger than the 64 MiB limit of --input"}
	}
	if err != nil {
		return nil, errors.New("cannot read input within the 64 MiB limit")
	}
	b = bytes.TrimSpace(b)
	if !utf8.Valid(b) || !json.Valid(b) || b[0] != '{' {
		return nil, errors.New("input must be one JSON object")
	}
	return b, nil
}

func (o options) display(out io.Writer, data []byte) error {
	if !json.Valid(data) {
		return errors.New("invalid command result. Check the action outcome before retrying")
	}
	if o.json {
		_, err := fmt.Fprintln(out, string(data))
		return err
	}
	data = bytes.TrimSpace(data)
	if data[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			return err
		}
		if len(items) == 0 {
			_, err := fmt.Fprintln(out, "No results.")
			return err
		}
		for i, item := range items {
			if _, err := fmt.Fprintf(out, "[%d]\n", i+1); err != nil {
				return err
			}
			if err := displayRecord(out, item); err != nil {
				return err
			}
		}
		return nil
	}
	return displayRecord(out, data)
}

func displayRecord(out io.Writer, data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		_, err = fmt.Fprintln(out, visibleJSON(compacted(data)))
		return err
	}
	if len(fields) == 0 {
		_, err := fmt.Fprintln(out, "No results.")
		return err
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		var value string
		var s string
		if bytes.HasPrefix(fields[key], []byte(`"`)) && json.Unmarshal(fields[key], &s) == nil {
			value = escaped(s)
		} else {
			value = visibleJSON(compacted(fields[key]))
		}
		if _, err := fmt.Fprintf(out, "%s: %s\n", escaped(key), value); err != nil {
			return err
		}
	}
	return nil
}

func escaped(s string) string {
	q := strconv.Quote(s)
	return q[1 : len(q)-1]
}

// compacted removes the formatting whitespace of a valid JSON text.
func compacted(data []byte) []byte {
	var b bytes.Buffer
	if json.Compact(&b, data) != nil {
		return data
	}
	return b.Bytes()
}

// visibleJSON prepares a JSON text for a terminal. It writes each character
// that a terminal does not show, such as a control or format character, as a
// \u escape, so that a string keeps its value. A literal line feed is only
// formatting in JSON and stays.
func visibleJSON(data []byte) string {
	var b strings.Builder
	for _, r := range string(data) {
		if r == '\n' || strconv.IsPrint(r) {
			b.WriteRune(r)
		} else {
			writeUnicodeEscape(&b, r)
		}
	}
	return b.String()
}

// writeUnicodeEscape writes r as the \u escape of JSON. A character above
// U+FFFF becomes the two escapes of its surrogate pair.
func writeUnicodeEscape(b *strings.Builder, r rune) {
	if r <= 0xffff {
		fmt.Fprintf(b, `\u%04x`, r)
		return
	}
	high, low := utf16.EncodeRune(r)
	fmt.Fprintf(b, `\u%04x\u%04x`, high, low)
}
