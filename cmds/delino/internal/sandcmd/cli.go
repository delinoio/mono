// SPDX-License-Identifier: Apache-2.0

// Package sandcmd implements the shared SandCrew and SandFlow command flags,
// output and sign-in lifecycle.
package sandcmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/term"
)

type Env struct {
	Args           []string
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	LookupEnv      func(string) (string, bool)
	HTTPClient     *http.Client
}

type App struct {
	sandapi.Config
	env                    Env
	commands               []*Command
	json, noColor, verbose bool
}

type Command struct {
	*flag.FlagSet
	operand string
	Run     func(context.Context, string) (proto.Message, error)
	Columns []string
}

type usageError struct{ error }

func Usage(msg string) error { return usageError{errors.New(msg)} }

func (a *App) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Func("api-url", "service API origin", func(v string) error {
		if !sandapi.ValidOrigin(v) {
			return errors.New("invalid API origin")
		}
		a.Origin = v
		return nil
	})
	fs.Func("org", "organization ID", func(v string) error {
		if strings.TrimSpace(v) == "" {
			return errors.New("empty organization")
		}
		a.Org = v
		return nil
	})
	fs.Func("output", "text or json", func(v string) error {
		if v != "text" && v != "json" {
			return errors.New("expected text or json")
		}
		a.json = v == "json"
		return nil
	})
	fs.BoolVar(&a.noColor, "no-color", false, "disable color")
	fs.BoolVar(&a.verbose, "verbose", false, "log RPC names to standard error")
	return fs
}

func (a *App) Command(name, operand string) *Command {
	cmd := &Command{FlagSet: a.flags(name), operand: operand}
	a.commands = append(a.commands, cmd)
	return cmd
}

func (a *App) color() bool { v, _ := a.LookupEnv(term.EnvNoColor); return !a.noColor && v == "" }

func Run(ctx context.Context, env Env, svc signin.Service, register func(*App)) int {
	if env.LookupEnv == nil {
		env.LookupEnv = os.LookupEnv
	}
	if env.Stdin == nil {
		env.Stdin = os.Stdin
	}
	if env.Stdout == nil {
		env.Stdout = os.Stdout
	}
	if env.Stderr == nil {
		env.Stderr = os.Stderr
	}
	a := &App{env: env, Config: sandapi.Config{Service: svc, LookupEnv: env.LookupEnv, HTTPClient: env.HTTPClient}}
	register(a)
	a.keys()
	err := a.run(ctx)
	if a.Login != nil && !a.Login.Drain(signin.DrainTimeout) {
		a.Logger.Warn("the command ends before the refreshed sign-in was stored")
	}
	if err == nil {
		return 0
	}
	code := 1
	var usage usageError
	if ctx.Err() == context.Canceled {
		code = 130
		err = errors.New("interrupted")
	} else if errors.As(err, &usage) {
		code = 2
	}
	fmt.Fprintln(env.Stderr, term.Paint(a.color(), term.Red, "error:"), term.SafeText(err.Error()))
	if code == 2 {
		fmt.Fprintf(env.Stderr, "Run 'delino %s help' for usage.\n", svc.Name)
	}
	return code
}

func (a *App) help(fs *flag.FlagSet, group string) error {
	w := &term.StickyWriter{W: a.env.Stdout}
	fmt.Fprintf(w, "Usage: delino %s ", a.Service.Name)
	if fs.Name() == "" {
		fmt.Fprintln(w, "<command> [flags] [arguments]\n\nCommands:")
		for _, cmd := range a.commands {
			if strings.HasPrefix(cmd.Name(), group) {
				fmt.Fprintf(w, "  %s %s\n", cmd.Name(), cmd.operand)
			}
		}
	} else {
		for _, cmd := range a.commands {
			if cmd.FlagSet == fs {
				fmt.Fprintf(w, "%s [flags] %s\n", cmd.Name(), cmd.operand)
			}
		}
	}
	fmt.Fprintf(w, "\nEnvironment: %s, %s, %s\nFlags:\n", a.Service.EnvAPIKey, a.Variable("API_URL"), a.Variable("ORG"))
	fs.SetOutput(w)
	fs.PrintDefaults()
	return w.Err
}

// Parse global flags on either side of the command and allow flags after
// the operand. Once -- is reached all remaining words are positional.
func (a *App) run(ctx context.Context) error {
	fs := a.flags("")
	args := a.env.Args
	var words []string
	var selected *Command
	for len(args) > 0 {
		if args[0] == "--" {
			words = append(words, args[1:]...)
			break
		}
		if strings.HasPrefix(args[0], "-") {
			n := 1
			name, _, attached := strings.Cut(strings.TrimLeft(args[0], "-"), "=")
			if f := fs.Lookup(name); f != nil && !attached && len(args) > 1 {
				if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !b.IsBoolFlag() {
					n++
				}
			}
			err := fs.Parse(args[:n])
			if errors.Is(err, flag.ErrHelp) {
				return a.help(fs, strings.Join(words, " "))
			}
			if err != nil {
				// flag errors may contain rejected flag values, including a URL with user info.
				return Usage("invalid or missing flag --" + name)
			}
			args = args[n:]
			continue
		}
		words = append(words, args[0])
		args = args[1:]
		if len(words) == 2 {
			for _, cmd := range a.commands {
				if cmd.Name() == strings.Join(words, " ") {
					selected = cmd
					fs = cmd.FlagSet
					break
				}
			}
		}
	}
	if slices.Equal(words, []string{"help"}) {
		return a.help(fs, "")
	}
	if selected == nil {
		return Usage("expected a command and subcommand")
	}
	id := ""
	if selected.operand != "" {
		if len(words) != 3 || strings.TrimSpace(words[2]) == "" {
			return Usage("expected " + selected.operand)
		}
		id = words[2]
	} else if len(words) != 2 {
		return Usage("unexpected operand")
	}
	needOrg := selected.Name() != "org list"
	if !needOrg {
		a.Org = ""
	}
	if err := a.Resolve(needOrg); err != nil {
		return Usage(err.Error())
	}
	if needOrg && a.Org == "" {
		return Usage("pass --org or set " + a.Variable("ORG"))
	}
	a.Logger = slog.New(slog.DiscardHandler)
	if a.verbose {
		a.Logger = slog.New(term.NewLogHandler(a.env.Stderr, a.color(), slog.LevelDebug))
	}
	a.Login = signin.New(signin.Options{LookupEnv: a.LookupEnv, HTTPClient: a.HTTPClient, Logger: a.Logger})
	if err := ctx.Err(); err != nil {
		return err
	}
	m, err := selected.Run(ctx, id)
	if err != nil || m == nil {
		return err
	}
	return a.Print(m, selected.Columns...)
}

// Read accepts a file or stdin, including an interrupt while waiting on a pipe.
func (a *App) Read(ctx context.Context, path string) (string, error) {
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	const limit = 1 << 20
	go func() {
		r := a.env.Stdin
		if path != "" && path != "-" {
			f, err := os.Open(path)
			if err != nil {
				done <- result{err: err}
				return
			}
			defer f.Close()
			r = f
		}
		data, err := io.ReadAll(io.LimitReader(r, limit+1))
		done <- result{data, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-done:
		if res.err != nil {
			return "", res.err
		}
		if len(res.data) > limit {
			return "", Usage("input exceeds 1 MiB")
		}
		return string(res.data), nil
	}
}

// OptionalString rejects an explicitly empty override. In particular a
// missing file name must never silently select stdin or remove a key expiry.
func (c *Command) OptionalString(name, help string) *string {
	var value string
	c.Func(name, help, func(v string) error {
		if v == "" {
			return errors.New("empty value")
		}
		value = v
		return nil
	})
	return &value
}

func (c *Command) Page() (size *int, token *string) {
	return c.Int("page-size", 0, "number of results (default set by service)"), c.String("page-token", "", "continue a list")
}

func PageSize(n int) (int32, error) {
	if n < 0 || n > 500 {
		return 0, Usage("--page-size must be between 0 and 500")
	}
	return int32(n), nil
}

func duration(s string) (time.Duration, error) {
	if strings.HasSuffix(s, "d") {
		const day = 24 * time.Hour
		d, err := strconv.ParseUint(strings.TrimSuffix(s, "d"), 10, 32)
		if err == nil && d > 0 && d <= uint64((1<<63-1)/day) {
			return time.Duration(d) * day, nil
		}
		return 0, Usage("invalid day count")
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, Usage("expected a positive duration")
	}
	return d, nil
}
