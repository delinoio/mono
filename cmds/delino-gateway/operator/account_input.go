// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	gateway "github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"golang.org/x/term"
)

// interactive reports a real terminal. Unlike terminal, it does not accept the
// null device that a program can have as its standard input.
func interactive(in io.Reader) bool {
	f, ok := in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func confirm(ctx context.Context, in io.Reader, notice io.Writer, question string) (bool, error) {
	if _, err := io.WriteString(notice, question); err != nil {
		return false, err
	}
	line, err := readLine(ctx, in, 1024)
	return strings.EqualFold(strings.TrimSpace(line), "yes"), err
}

// readLine reads single bytes, so that the next reader of a terminal gets the
// rest of the input.
func readLine(ctx context.Context, in io.Reader, limit int) (string, error) {
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		var line []byte
		one := make([]byte, 1)
		for len(line) < limit {
			n, err := in.Read(one)
			if n == 1 && one[0] == '\n' || err != nil && len(line) > 0 {
				break
			}
			if err != nil {
				done <- result{"", errors.New("could not read the answer")}
				return
			}
			line = append(line, one[:n]...)
		}
		done <- result{string(line), nil}
	}()
	select {
	case r := <-done:
		return r.text, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// readAll reads until the end of a stream or of the context. A program can leave
// its end of a pipe open, and a signal only cancels the context.
func readAll(ctx context.Context, in io.Reader) ([]byte, error) {
	type result struct {
		raw []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		raw, err := io.ReadAll(in)
		done <- result{raw, err}
	}()
	select {
	case r := <-done:
		return r.raw, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// readHidden reads a line without echo and restores the terminal also when the
// person presses Ctrl+C.
func readHidden(ctx context.Context, f *os.File) (string, error) {
	fd := int(f.Fd())
	before, err := term.GetState(fd)
	if err != nil {
		return "", errors.New("could not hide the input of this terminal")
	}
	type result struct {
		line []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		line, err := term.ReadPassword(fd)
		done <- result{line, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return "", errors.New("could not read from the terminal")
		}
		return string(r.line), nil
	case <-ctx.Done():
		_ = term.Restore(fd, before)
		return "", ctx.Err()
	}
}

// keyEntry is a key with the statement of the person. form is set when a
// browser waits for the outcome.
type keyEntry struct {
	key    connect.Secret
	own    bool
	issued bool
	form   *connect.Form
	entry  connect.Entry
}

func (e keyEntry) account(args accountOptions) connect.Account {
	name := args.name
	if name == "" {
		name = args.target
	}
	return connect.Account{Name: name, Key: e.key, Tier: args.tier, Plan: args.plan, ExpiresAt: args.expires, Issued: e.issued}
}

func (e keyEntry) reply(ok bool, text string) {
	if e.form != nil {
		e.entry.Reply(ok, text)
	}
}

func (e keyEntry) answer(r connect.Result) {
	if r.Status == connect.Failed {
		e.reply(false, r.Failure())
		return
	}
	e.reply(true, "The gateway saved the key encrypted. The command checks it now and shows the result.")
}

func (e keyEntry) close() {
	if e.form != nil {
		e.form.Close()
	}
}

// keyInput gets the key from the person. It never writes it anywhere.
type keyInput struct {
	args                  accountOptions
	service               connect.Service
	account, pool, server string
	replace               bool
	in                    io.Reader
	notice                io.Writer
}

// firstByteTimeout ends the wait for a standard input that a program left open
// without data. A secret manager can need time to unlock.
var firstByteTimeout = 20 * time.Second

// errKeyOptions refuses key options that the chosen way cannot apply.
var errKeyOptions = errors.New("--key-limit and --key-expiration work only with the OpenRouter sign-in. For openrouter, add --oauth. Otherwise, remove them")

func (i keyInput) read(ctx context.Context) (keyEntry, error) {
	source := i.args.source
	value := os.Getenv(providerKeyVariable)
	// Only the OpenRouter sign-in uses the key options. parseAccount refuses them
	// with another option, but the automatic choice is known only here.
	limited := i.args.key != (connect.KeyOptions{})
	supplied := func(raw string) (keyEntry, error) {
		if limited {
			return keyEntry{}, errKeyOptions
		}
		key, err := connect.NewSecret(raw)
		return keyEntry{key: key, own: i.args.own}, err
	}
	if source == sourceAuto {
		switch {
		case value != "":
			return supplied(value)
		case interactive(i.in):
			source = sourcePrompt
		default:
			raw, found, err := i.piped(ctx, firstByteTimeout)
			if err != nil {
				return keyEntry{}, err
			}
			if found {
				return supplied(raw)
			}
			if !connect.BrowserAvailable() {
				if limited {
					return keyEntry{}, errKeyOptions
				}
				return keyEntry{}, errors.New("supply the key in " + providerKeyVariable + " or on standard input. To paste it into a page on this computer, use --local-form")
			}
			source = sourceForm
			if i.service.ID == connect.OpenRouterService && !i.replace {
				source = sourceOAuth
			}
		}
	}
	if limited && source != sourceOAuth {
		return keyEntry{}, errKeyOptions
	}
	switch source {
	case sourceStdin:
		raw, found, err := i.piped(ctx, 0)
		if err == nil && !found {
			err = connect.ErrKey
		}
		if err != nil {
			return keyEntry{}, err
		}
		return supplied(raw)
	case sourcePrompt:
		return i.prompt(ctx)
	case sourceOAuth:
		return i.oauth(ctx)
	}
	return i.form(ctx, nil)
}

// piped reads one key from a stream. It reports false when the stream ends or
// stays silent.
func (i keyInput) piped(ctx context.Context, silence time.Duration) (string, bool, error) {
	if interactive(i.in) {
		return "", false, errors.New("pipe the key, or use --open to enter it without echo")
	}
	reader := bufio.NewReader(i.in)
	first := make(chan error, 1)
	go func() {
		_, err := reader.Peek(1)
		first <- err
	}()
	var timeout <-chan time.Time
	if silence > 0 {
		timeout = time.After(silence)
	}
	select {
	case err := <-first:
		if err != nil {
			return "", false, nil
		}
	case <-timeout:
		return "", false, nil
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
	raw, err := readAll(ctx, io.LimitReader(reader, 1<<17))
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if err != nil {
		return "", false, errors.New("could not read the key")
	}
	return string(raw), strings.TrimSpace(string(raw)) != "", nil
}

func (i keyInput) show(address string) {
	if !i.args.noBrowser && connect.BrowserAvailable() {
		// The address is on the screen, so a failure needs no other action.
		_ = connect.OpenBrowser(address)
	}
}

// attest asks the person in the terminal. An option or the page replaces it.
func (i keyInput) attest(ctx context.Context) (bool, error) {
	if i.args.own || i.replace {
		return i.args.own, nil
	}
	if !interactive(i.in) {
		return false, errors.New(ownStatement)
	}
	policy := ""
	if i.service.PolicyURL != "" {
		policy = "The provider's policy: " + i.service.PolicyURL + "\n"
	}
	ok, err := confirm(ctx, i.in, i.notice, policy+"Does this "+escaped(cmp.Or(i.service.Name, "provider"))+" account belong to you, and do the provider's terms allow you to use it through a gateway? Type yes to confirm: ")
	if err == nil && !ok {
		err = errors.New("nothing was saved, because you did not confirm the statement")
	}
	return ok, err
}

func (i keyInput) prompt(ctx context.Context) (keyEntry, error) {
	f, ok := i.in.(*os.File)
	if !ok || !interactive(i.in) {
		return keyEntry{}, errors.New("--open needs a terminal. Use --local-form to enter the key in a browser")
	}
	own, err := i.attest(ctx)
	if err != nil {
		return keyEntry{}, err
	}
	if i.service.KeyURL != "" {
		fmt.Fprintf(i.notice, "Create an API key at %s\n", i.service.KeyURL)
		if i.args.source == sourcePrompt {
			i.show(i.service.KeyURL)
		}
	}
	fmt.Fprint(i.notice, "Paste the key (it stays hidden): ")
	raw, err := readHidden(ctx, f)
	fmt.Fprintln(i.notice)
	if err != nil {
		return keyEntry{}, err
	}
	key, err := connect.NewSecret(raw)
	return keyEntry{key: key, own: own}, err
}

func (i keyInput) oauth(ctx context.Context) (keyEntry, error) {
	if i.service.ID != connect.OpenRouterService {
		return keyEntry{}, errors.New("only openrouter supports --oauth. Create a key at the provider and use --open or --local-form")
	}
	i.args.key.Label = "delino-gateway " + i.account
	a, err := connect.NewAuthorization(i.args.key)
	if err != nil {
		return keyEntry{}, err
	}
	if !i.args.headless {
		return i.form(ctx, a)
	}
	own, err := i.attest(ctx)
	if err != nil {
		return keyEntry{}, err
	}
	address := a.URL("", "")
	fmt.Fprintf(i.notice, "Open %s\nApprove the key there, then enter the code: ", address)
	i.show(address)
	// The code is useless without the verifier of this process.
	code, err := readLine(ctx, i.in, 1024)
	if err != nil {
		return keyEntry{}, err
	}
	key, err := a.Exchange(ctx, strings.TrimSpace(code))
	return keyEntry{key: key, own: own, issued: true}, err
}

func (i keyInput) form(ctx context.Context, a *connect.Authorization) (keyEntry, error) {
	form, err := connect.OpenForm(connect.Page{
		Service: cmp.Or(i.service.Name, "provider"), Account: i.account, Pool: i.pool, Server: i.server,
		KeyURL: i.service.KeyURL, PolicyURL: i.service.PolicyURL,
		Replace: i.replace, Confirmed: i.args.own, Authorization: a,
	}, 0)
	if err != nil {
		return keyEntry{}, err
	}
	fmt.Fprintf(i.notice, "Open this page on this computer to continue. It closes after one submission or 10 minutes.\n%s\n", form.URL())
	i.show(form.URL())
	entry, err := form.Wait(ctx)
	if err != nil {
		form.Close()
		return keyEntry{}, err
	}
	return keyEntry{key: entry.Key, own: i.args.own || entry.OwnAccount, issued: a != nil, form: form, entry: entry}, nil
}

// maxBatch is the size of a pool, because all accounts of a batch join one.
const maxBatch = gateway.MaxPoolMembers

// batch reads all accounts before the first call, so that a mistake in a line
// stops the command before it changes anything. Only a reason that the gateway
// alone knows, such as a full pool, can still refuse a single account.
func (i keyInput) batch(ctx context.Context) ([]connect.Account, error) {
	if !i.args.own {
		return nil, errors.New(ownStatement)
	}
	if interactive(i.in) {
		return nil, errors.New("pipe the accounts to standard input, one per line")
	}
	raw, err := readAll(ctx, io.LimitReader(i.in, 8<<20+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(raw) > 8<<20 {
		return nil, errors.New("could not read the accounts")
	}
	var out []connect.Account
	for number, line := range bytes.Split(raw, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		// An error names only the line, because the text contains a key.
		wrong := fmt.Errorf("line %d of the accounts is not valid. Use NAME=KEY, or a JSON object with Name, Secret and the optional Tier, Plan and ExpiresAt. Nothing was saved", number+1)
		a := connect.Account{Tier: i.args.tier, Plan: i.args.plan, ExpiresAt: i.args.expires}
		var key string
		if !utf8.Valid(line) {
			return nil, wrong // JSON would silently change the name or the key.
		}
		if line[0] == '{' {
			var row struct {
				Name, Secret string
				Tier         *int
				Plan         *plans.Plan
				ExpiresAt    *time.Time
			}
			decoder := json.NewDecoder(bytes.NewReader(line))
			decoder.DisallowUnknownFields()
			// The trimmed line must end with the object. Decoder.More is false
			// before a stray '}' or ']', so it would ignore the rest of the line.
			if decoder.Decode(&row) != nil || decoder.InputOffset() != int64(len(line)) {
				return nil, wrong
			}
			a.Name, key = row.Name, row.Secret
			if row.Tier != nil {
				a.Tier = row.Tier
			}
			if row.Plan != nil {
				a.Plan = row.Plan
			}
			if row.ExpiresAt != nil {
				a.ExpiresAt = row.ExpiresAt
			}
		} else {
			name, value, found := strings.Cut(string(line), "=")
			if !found {
				return nil, wrong
			}
			a.Name, key = strings.TrimSpace(name), value
		}
		if a.Key, err = connect.NewSecret(key); err != nil || slices.ContainsFunc(out, func(other connect.Account) bool { return other.Name == a.Name }) {
			return nil, wrong
		}
		if err := gateway.ValidateAccount(a.Name, i.pool, a.Tier, a.Plan); err != nil {
			return nil, fmt.Errorf("line %d of the accounts is not valid. %s Nothing was saved", number+1, inputProblem(err))
		}
		out = append(out, a)
	}
	if len(out) == 0 || len(out) > maxBatch {
		return nil, fmt.Errorf("supply 1 to %d accounts, one per line", maxBatch)
	}
	return out, nil
}

// inputProblem describes a schema.Error. It has only field names and fixed text,
// so it cannot disclose a key.
func inputProblem(err error) string {
	var p *schema.Error
	if !errors.As(err, &p) {
		return "The input is not valid."
	}
	return strings.TrimSpace(p.Field + ": " + p.Message + " " + p.Hint)
}
