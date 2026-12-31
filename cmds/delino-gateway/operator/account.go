// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	gateway "github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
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

func (o options) account(ctx context.Context, in io.Reader, out, notice io.Writer) (commandErr error) {
	if len(o.args) == 1 || o.args[1] == "help" {
		_, err := io.WriteString(out, accountHelp)
		return err
	}
	args, err := parseAccount(o.args[1:])
	if err != nil {
		return err
	}
	m := o.manager(args.cloud)
	defer func() {
		// Account results can convert an interrupted refresh into a structured
		// failure. Restore the signal for the command after reporting the results.
		if interrupted := m.interruptedRefresh(); interrupted != nil {
			commandErr = interrupted
		}
	}()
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
