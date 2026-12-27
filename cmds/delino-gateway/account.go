// SPDX-License-Identifier: Apache-2.0

package main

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
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	gateway "github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"golang.org/x/term"
)

const providerKeyVariable = "DELINO_GATEWAY_PROVIDER_KEY"

type accountCommand string

const (
	accountConnect   accountCommand = "connect"
	accountReconnect accountCommand = "reconnect"
	accountList      accountCommand = "list"
	accountStatus    accountCommand = "status"
	accountRemove    accountCommand = "remove"
)

// keySource selects how the person supplies the provider key.
type keySource string

const (
	sourceAuto   keySource = ""
	sourceStdin  keySource = "--stdin"
	sourceBatch  keySource = "--batch"
	sourcePrompt keySource = "--open"
	sourceForm   keySource = "--local-form"
	sourceOAuth  keySource = "--oauth"
)

type accountOptions struct {
	command                                        accountCommand
	target                                         string // A service or an account name.
	name, pool                                     string
	source                                         keySource
	tier                                           *int
	plan                                           *plans.Plan
	expires                                        *time.Time
	key                                            connect.KeyOptions
	testModel                                      string
	cloud, own, test, noCheck, noBrowser, headless bool
	yes                                            bool
}

const accountUsage = `use account connect SERVICE --name NAME --pool POOL, account list, account status [NAME], account reconnect NAME or account remove NAME. Run delino-gateway account help for the options`

const accountHelp = `Connect your own AI subscriptions to a gateway
  delino-gateway account connect SERVICE --name NAME --pool POOL [options]
  delino-gateway account connect SERVICE --pool POOL --batch --own-account [options]
  delino-gateway account list
  delino-gateway account status [NAME [--test]]
  delino-gateway account reconnect NAME [options]
  delino-gateway account remove NAME [--yes]

The key (by default, the first of these that is available):
  DELINO_GATEWAY_PROVIDER_KEY, or one key on standard input (--stdin)
  --open          Open the provider's key page and read the key in the terminal without echo
  --local-form    Open a one-time page on this computer where the person pastes the key
  --oauth         Sign in at OpenRouter. Add --no-callback to enter the code by hand
  --batch         Several accounts on standard input: NAME=KEY or one JSON object per line
  --no-browser    Print the address instead of opening a browser

The account:
  --own-account   State that the account is yours and that the provider's terms allow this use
  --tier N        Tier in the pool. A higher tier serves only when no lower tier can
  --plan NAME     Tier of the subscription, for example Go
  --fee USD       Fee of one billing cycle
  --renews DATE   Start of a billing cycle or the next renewal date (YYYY-MM-DD)
  --cycle-months N, --key-expires DATE
  --key-limit USD, --key-expiration 30-days   Defaults on the OpenRouter page.
                  They work only with the OpenRouter sign-in

After connecting:
  --test          Send one real request. It can cost money. --test-model ID selects the model
  --no-check      Do not wait for the free check of the key

Options: --cloud, --json, --url URL, --workspace ID
`

func parseAccount(args []string) (accountOptions, error) {
	o := accountOptions{plan: &plans.Plan{}}
	usage := errors.New(accountUsage)
	date := func(value string) (time.Time, error) {
		for _, layout := range []string{time.DateOnly, time.RFC3339} {
			if t, err := time.Parse(layout, value); err == nil {
				return t.UTC(), nil
			}
		}
		return time.Time{}, errors.New("use a date such as 2030-01-15")
	}
	var words []string
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch arg {
		case "--cloud":
			o.cloud = true
			continue
		case "--own-account":
			o.own = true
			continue
		case "--test":
			o.test = true
			continue
		case "--no-check":
			o.noCheck = true
			continue
		case "--no-browser":
			o.noBrowser = true
			continue
		case "--no-callback":
			o.headless = true
			continue
		case "--yes":
			o.yes = true
			continue
		case string(sourceStdin), string(sourceBatch), string(sourcePrompt), string(sourceForm), string(sourceOAuth):
			if o.source != sourceAuto && o.source != keySource(arg) {
				return o, errors.New("select one of --stdin, --batch, --open, --local-form and --oauth")
			}
			o.source = keySource(arg)
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			words = append(words, arg)
			continue
		}
		known := slices.Contains([]string{"--name", "--pool", "--tier", "--plan", "--fee", "--renews", "--cycle-months", "--key-expires", "--key-limit", "--key-expiration", "--test-model"}, arg)
		if !known {
			// Never repeat it. A person can paste a key in the wrong place.
			return o, errors.New("unknown option. Run delino-gateway account help")
		}
		if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "--") {
			return o, errors.New("missing value for " + arg)
		}
		value := args[0]
		args = args[1:]
		var err error
		switch arg {
		case "--name":
			o.name = value
		case "--pool":
			o.pool = value
		case "--tier":
			var tier int
			if tier, err = strconv.Atoi(value); err != nil {
				return o, errors.New("--tier must be a number")
			}
			o.tier = &tier
		case "--plan":
			o.plan.Name = value
		case "--fee":
			o.plan.FeeUSD = value
		case "--renews":
			if o.plan.CycleStart, err = date(value); err != nil {
				return o, err
			}
		case "--cycle-months":
			if o.plan.CycleMonths, err = strconv.Atoi(value); err != nil {
				return o, errors.New("--cycle-months must be a number")
			}
		case "--key-expires":
			at, err := date(value)
			if err != nil {
				return o, err
			}
			o.expires = &at
		case "--key-limit":
			o.key.LimitUSD = value
		case "--key-expiration":
			o.key.Expiration = connect.Expiration(value)
		case "--test-model":
			o.testModel = value
		}
	}
	if o.plan.Empty() {
		o.plan = nil
	} else if err := o.plan.Validate(); err != nil {
		return o, err
	}
	if err := o.key.Validate(); err != nil {
		return o, err
	}
	if len(words) == 0 {
		return o, usage
	}
	o.command = accountCommand(words[0])
	if len(words) == 2 {
		o.target = words[1]
	}
	// An option that has no effect is a mistake of the caller.
	connects := o.command == accountConnect || o.command == accountReconnect
	if len(words) > 2 || o.yes && o.command != accountRemove ||
		!connects && (o.source != sourceAuto || o.plan != nil || o.expires != nil || o.own || o.noCheck || o.noBrowser || o.key != (connect.KeyOptions{})) ||
		o.command != accountConnect && (o.name != "" || o.pool != "" || o.tier != nil) ||
		o.headless && o.source != sourceOAuth || o.key != (connect.KeyOptions{}) && o.source != sourceAuto && o.source != sourceOAuth || o.testModel != "" && !o.test || o.test && (o.command == accountList || o.command == accountRemove) {
		return o, usage
	}
	switch o.command {
	case accountConnect:
		if o.target == "" || o.pool == "" || (o.name == "") != (o.source == sourceBatch) {
			return o, usage
		}
		// Refuse them before the OpenRouter sign-in creates a key. The lines of a
		// batch supply the names.
		if err := gateway.ValidateAccount(cmp.Or(o.name, "batch"), o.pool, o.tier, o.plan); err != nil {
			return o, errors.New("an account option is not valid. " + inputProblem(err))
		}
	case accountReconnect:
		if o.target == "" || o.source == sourceBatch {
			return o, usage
		}
	case accountRemove:
		if o.target == "" {
			return o, usage
		}
	case accountStatus:
		if o.test && o.target == "" {
			return o, usage
		}
	case accountList:
		if o.target != "" {
			return o, usage
		}
	default:
		return o, usage
	}
	return o, nil
}

const ownStatement = "state that the account is your own and that the provider's terms allow you to use it through a gateway. Read the provider's policy, then repeat the command with --own-account"

func (o options) account(ctx context.Context, in io.Reader, out, notice io.Writer) error {
	if len(o.args) == 1 || o.args[1] == "help" {
		_, err := io.WriteString(out, accountHelp)
		return err
	}
	args, err := parseAccount(o.args[1:])
	if err != nil {
		return err
	}
	m := o.manager(args.cloud)
	connection, err := m.connection(ctx)
	if err != nil {
		return err
	}
	k := &connect.Connector{Caller: m, Commands: connect.Commands{Cloud: args.cloud, URL: o.flags.URL, Workspace: o.flags.Workspace}}
	switch args.command {
	case accountList, accountStatus:
		if args.test {
			fmt.Fprintln(notice, testNotice)
			r, err := k.TestAccount(ctx, args.target, args.testModel)
			if err != nil {
				return err
			}
			return o.printResults(out, []connect.Result{r}, false)
		}
		reports, err := k.Accounts(ctx, args.target)
		if err != nil {
			return err
		}
		if o.json {
			return json.NewEncoder(out).Encode(reports)
		}
		if args.command == accountList {
			return printAccounts(out, reports)
		}
		for _, r := range reports {
			if err := printAccount(out, r); err != nil {
				return err
			}
		}
		if len(reports) == 0 {
			_, err = fmt.Fprintln(out, "No accounts. Connect one with delino-gateway account connect.")
		}
		return err
	case accountRemove:
		return o.removeAccount(ctx, k, args, in, out, notice)
	}

	input := keyInput{args: args, in: in, notice: notice, server: connection.URL}
	var results []connect.Result
	if args.command == accountReconnect {
		target, err := k.Find(ctx, args.target)
		if err != nil {
			return err
		}
		input.service, input.account, input.pool, input.replace = target.Service, target.Name, strings.Join(target.Pools, ", "), true
		entry, err := input.read(ctx)
		if err != nil {
			return err
		}
		r := k.Reconnect(ctx, target, entry.account(args), entry.own)
		results = []connect.Result{r}
		defer entry.close()
		entry.answer(r)
	} else {
		if input.service, err = connect.Lookup(ctx, m, args.target); err != nil {
			return err
		}
		input.account, input.pool = args.name, args.pool
		if args.source == sourceBatch {
			accounts, err := input.batch(ctx)
			if err != nil {
				return err
			}
			results = k.ConnectBatch(ctx, input.service, args.pool, accounts)
		} else {
			entry, err := input.read(ctx)
			if err != nil {
				return err
			}
			defer entry.close()
			if !entry.own {
				entry.reply(false, "Nothing was saved, because the statement about the account is missing.")
				return errors.New(ownStatement)
			}
			r := k.Connect(ctx, input.service, args.pool, entry.account(args))
			results = []connect.Result{r}
			entry.answer(r)
		}
	}
	saved := slices.ContainsFunc(results, func(r connect.Result) bool { return r.Status != connect.Failed })
	if saved && !args.noCheck {
		fmt.Fprintln(notice, "Saved. Waiting up to 30 seconds for the free check of the key.")
	}
	k.Check(ctx, results, !args.noCheck)
	if args.test && saved {
		fmt.Fprintln(notice, testNotice)
		for i := range results {
			k.Test(ctx, &results[i], args.testModel)
		}
	}
	return o.printResults(out, results, args.source == sourceBatch)
}

const testNotice = "Sending one real test request for each account. It can cost money."

// printResults shows the results and fails when an account does not work.
func (o options) printResults(out io.Writer, results []connect.Result, list bool) error {
	var err error
	if o.json {
		var value any = results
		if !list {
			value = results[0]
		}
		err = json.NewEncoder(out).Encode(value)
	} else {
		for _, r := range results {
			if err = printResult(out, r); err != nil {
				break
			}
		}
	}
	if err != nil {
		return err
	}
	bad := 0
	for _, r := range results {
		if r.Status == connect.Failed || r.Status == connect.Rejected {
			bad++
		}
	}
	if bad == 0 {
		return nil
	}
	err = fmt.Errorf("accounts that need attention: %d of %d. See the result", bad, len(results))
	// One account that is not a batch has one failed call, so its diagnostic
	// names that call like the one of every other failed call.
	if !list && results[0].Error != nil {
		return accountFailure{err, results[0].Error}
	}
	return err
}

// accountFailure keeps the summary of a result as its text and carries the
// failed call, so that main prints the code, request ID and field.
type accountFailure struct {
	error
	problem *connect.Problem
}

func (f accountFailure) Unwrap() error { return f.problem }

func (o options) removeAccount(ctx context.Context, k *connect.Connector, args accountOptions, in io.Reader, out, notice io.Writer) error {
	target, err := k.Find(ctx, args.target)
	if err != nil {
		return err
	}
	if !args.yes {
		fmt.Fprintf(notice, "This removes the key of the account %s from the gateway and from the pools (%s).\n", escaped(target.Name), escaped(strings.Join(target.Pools, ", ")))
		if !interactive(in) {
			return errors.New("repeat the command with --yes to remove the account")
		}
		if ok, err := confirm(ctx, in, notice, "Remove it? Type yes to continue: "); err != nil || !ok {
			return errors.Join(err, errors.New("nothing was removed"))
		}
	}
	if err := k.Remove(ctx, target.Name); err != nil {
		return err
	}
	result := struct {
		Name    string
		Removed bool
		Note    string
	}{target.Name, true, "The key is still valid at the provider. Delete it there if you no longer need it."}
	if target.Service.KeyURL != "" {
		result.Note += " See " + target.Service.KeyURL
	}
	return o.displayValue(out, result)
}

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

func printAccounts(out io.Writer, reports []connect.Report) error {
	if len(reports) == 0 {
		_, err := fmt.Fprintln(out, "No accounts. Connect one with delino-gateway account connect.")
		return err
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "ACCOUNT\tSTATUS\tPOOLS\tMODELS\tUNTIL\tNEXT STEP")
	for _, r := range reports {
		models, until, step := "-", "-", "-"
		if r.Models != nil {
			models = strconv.Itoa(*r.Models)
		}
		if r.Until != nil {
			until = r.Until.Format(time.RFC3339)
		}
		if len(r.NextSteps) > 0 {
			step = string(r.NextSteps[0].Code)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", escaped(r.Name), escaped(r.Status), escaped(strings.Join(r.Pools, ",")), models, until, step)
	}
	return table.Flush()
}

func printSteps(b *strings.Builder, steps []connect.Step) {
	if len(steps) > 0 {
		b.WriteString("Next steps:\n")
	}
	for _, s := range steps {
		fmt.Fprintf(b, "  %s: %s\n", s.Code, escapedText(s.Text))
		if s.Command != "" {
			fmt.Fprintf(b, "    %s\n", escapedText(s.Command))
		}
	}
}

// escapedText writes each control or format character as a \u escape sequence
// and removes nothing, so that the text still identifies the stored value. The
// escape is the one of JSON, so a command with a JSON input keeps its value.
// Every other character stays, also quotes and backslashes, so that a person
// can copy a command.
func escapedText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			writeUnicodeEscape(&b, r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func writeOverview(b *strings.Builder, o connect.Overview) {
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(b, "%s: %s\n", name, escaped(value))
		}
	}
	at := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.Format(time.RFC3339)
	}
	dollars := func(v *string) string {
		if v == nil {
			return ""
		}
		return *v + " USD"
	}
	line("Gateway status", o.Status)
	line("Until", at(o.Until))
	line("Pools", strings.Join(o.Pools, ", "))
	line("Providers", strings.Join(o.Providers, ", "))
	if o.Models != nil {
		text := strconv.Itoa(*o.Models)
		if o.UnpricedModels > 0 {
			text += " (" + strconv.Itoa(o.UnpricedModels) + " without a price)"
		}
		if len(o.ModelNames) > 0 {
			text += ", for example " + strings.Join(o.ModelNames[:min(3, len(o.ModelNames))], ", ")
		}
		line("Models", text)
	}
	line("Aliases", strings.Join(o.Aliases, ", "))
	line("Plan", o.Plan)
	line("Fee", dollars(o.FeeUSD))
	line("Use at list prices", dollars(o.Value))
	line("Renews", at(o.RenewsAt))
	line("Key expires", at(o.KeyEnds))
	line("Last used", at(o.LastUsed))
	for _, w := range o.Windows {
		used := "usage unknown"
		if w.PercentUsed != nil {
			used = strconv.FormatFloat(*w.PercentUsed, 'f', -1, 64) + "% used"
		}
		if w.Source != "" {
			used += " (" + string(w.Source) + ")"
		}
		if w.ResetsAt != nil {
			used += ", resets " + at(w.ResetsAt)
		}
		line("Window "+string(w.Kind), used)
	}
}

func printAccount(out io.Writer, r connect.Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Account: %s\n", escaped(r.Name))
	writeOverview(&b, r.Overview)
	printSteps(&b, r.NextSteps)
	_, err := io.WriteString(out, b.String())
	return err
}

func printResult(out io.Writer, r connect.Result) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Account: %s\nResult: %s", escaped(r.Name), r.Status)
	if r.CheckedBy != connect.Unchecked {
		fmt.Fprintf(&b, " (%s)", r.CheckedBy)
	}
	b.WriteString("\n")
	if r.Replaced {
		b.WriteString("The key of the existing account was replaced.\n")
	}
	if r.Error != nil {
		fmt.Fprintf(&b, "Error: %s\nCode: %s\n", escapedText(r.Error.Error()), escapedText(r.Error.Code))
		if r.Error.Field != "" {
			fmt.Fprintf(&b, "Field: %s\n", escapedText(r.Error.Field))
		}
	}
	if r.Overview != nil {
		writeOverview(&b, *r.Overview)
	}
	printSteps(&b, r.NextSteps)
	_, err := io.WriteString(out, b.String())
	return err
}
