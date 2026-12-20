// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Operand names of the commands whose help shows their operands.
var (
	sessionDownloadOperands = []string{"session-id", "guest-path", "local-path"}
	// sessionExecSynopsis is not a plain operand list: the guest command
	// follows a "--" separator and takes its own arguments.
	sessionExecSynopsis = "<session-id> -- <command> [arguments]"
)

// operandSynopses is the single source of the operand synopsis of each
// command that documents its operands in its help. The help text and the
// usage errors of the command both read it through commandUsage. A command
// that is not listed shows only "[flags]".
var operandSynopses = map[string]string{
	"session exec":     sessionExecSynopsis,
	"session download": operandList(sessionDownloadOperands),
}

func operandList(names []string) string {
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = "<" + n + ">"
	}
	return strings.Join(parts, " ")
}

// commandUsage returns the usage synopsis of the named command, such as
// "sandrun session exec [flags] <session-id> -- <command> [arguments]". The
// operands of a command that has a recorded synopsis come from operandSynopses;
// otherwise names list the required operands.
func commandUsage(name string, names []string) string {
	synopsis, ok := operandSynopses[name]
	if !ok {
		synopsis = operandList(names)
	}
	usage := "sandrun " + name + " [flags]"
	if synopsis != "" {
		usage += " " + synopsis
	}
	return usage
}

// positional parses fs and requires exactly the named positional arguments.
func (a *app) positional(fs *flag.FlagSet, args []string, names ...string) ([]string, error) {
	rest, err := a.parse(fs, args)
	if err != nil {
		return nil, err
	}
	if len(rest) != len(names) {
		return nil, usageErr("usage: %s", commandUsage(fs.Name(), names))
	}
	return rest, nil
}

func (a *app) help(_ context.Context, name string, args []string) error {
	if _, err := a.positional(a.newFlags(name), args); err != nil {
		return err
	}
	return a.usage(a.env.Stdout)
}

func (a *app) version(_ context.Context, name string, args []string) error {
	if _, err := a.positional(a.newFlags(name), args); err != nil {
		return err
	}
	_, err := fmt.Fprintln(a.env.Stdout, Version)
	return err
}

// int32Flag is a flag.Value for an int32 option that rejects values that
// do not fit instead of wrapping them.
type int32Flag struct {
	v   int32
	set bool
}

func (f *int32Flag) String() string { return strconv.FormatInt(int64(f.v), 10) }

func (f *int32Flag) Set(s string) error {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return fmt.Errorf("value out of range: must be between %d and %d", math.MinInt32, math.MaxInt32)
		}
		return errors.New("parse error")
	}
	f.v, f.set = int32(n), true
	return nil
}

// int64Flag is a flag.Value that records whether it was set.
type int64Flag struct {
	v   int64
	set bool
}

func (f *int64Flag) String() string { return strconv.FormatInt(f.v, 10) }

func (f *int64Flag) Set(s string) error {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return errors.New("parse error")
	}
	f.v, f.set = n, true
	return nil
}

// stringFlag is a flag.Value that records whether it was set.
type stringFlag struct {
	v   string
	set bool
}

func (f *stringFlag) String() string     { return f.v }
func (f *stringFlag) Set(s string) error { f.v, f.set = s, true; return nil }

// multiFlag collects a repeatable flag.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(s string) error { *m = append(*m, s); return nil }

// parseDuration parses Go duration syntax and whole days ("7d").
func parseDuration(flagName, s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.ParseInt(d, 10, 64)
		if err != nil || n < 0 || n > math.MaxInt64/int64(24*time.Hour) {
			return 0, usageErr("--%s: invalid duration %q", flagName, s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, usageErr("--%s: invalid duration %q", flagName, s)
	}
	return d, nil
}

// readSecret reads a credential from the file of a --*-file flag or from
// standard input, and removes one trailing line break. Credentials never
// come from command-line arguments, which other local users can read.
func (a *app) readSecret(file, what string) (string, error) {
	var b []byte
	var err error
	if file != "" {
		b, err = os.ReadFile(file)
	} else {
		const limitMiB = 1
		const limitBytes = limitMiB << 20
		// One extra byte distinguishes overflow from an input at the limit, so
		// oversized input is rejected and never silently truncated.
		b, err = io.ReadAll(io.LimitReader(a.env.Stdin, int64(limitBytes)+1))
		if len(b) > limitBytes {
			return "", usageErr("standard input for %s exceeds the %d MiB limit", what, limitMiB)
		}
	}
	if err != nil {
		return "", fmt.Errorf("read the %s: %w", what, err)
	}
	s := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if s == "" {
		return "", usageErr("the %s is empty: pass it on standard input or with a --*-file flag", what)
	}
	return s, nil
}

// Enum parsers. Each accepts the lowercase value name with hyphens.

func parseEnum[E ~int32](flagName, s string, values map[string]E) (E, error) {
	if v, ok := values[s]; ok {
		return v, nil
	}
	names := make([]string, 0, len(values))
	for k := range values {
		names = append(names, k)
	}
	sortStrings(names)
	return 0, usageErr("--%s must be one of %s", flagName, strings.Join(names, ", "))
}

var (
	roleValues = map[string]sandrunv1.Role{"admin": sandrunv1.Role_ROLE_ADMIN, "member": sandrunv1.Role_ROLE_MEMBER}
	osValues   = map[string]sandrunv1.GuestOs{
		"linux": sandrunv1.GuestOs_GUEST_OS_LINUX, "macos": sandrunv1.GuestOs_GUEST_OS_MACOS, "windows": sandrunv1.GuestOs_GUEST_OS_WINDOWS,
	}
	kindValues = map[string]sandrunv1.WorkloadKind{
		"github-job": sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, "agent-session": sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION,
		"dev-session": sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION,
	}
	priorityValues = map[string]sandrunv1.Priority{
		"high": sandrunv1.Priority_PRIORITY_HIGH, "normal": sandrunv1.Priority_PRIORITY_NORMAL, "low": sandrunv1.Priority_PRIORITY_LOW,
	}
	vendorValues = map[string]sandrunv1.AgentVendor{
		"claude-code": sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, "cursor": sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR,
		"openai-codex": sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX, "devin": sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN,
	}
	requestStateValues = map[string]sandrunv1.RequestState{
		"queued": sandrunv1.RequestState_REQUEST_STATE_QUEUED, "starting": sandrunv1.RequestState_REQUEST_STATE_STARTING,
		"running": sandrunv1.RequestState_REQUEST_STATE_RUNNING, "ended": sandrunv1.RequestState_REQUEST_STATE_ENDED,
		"canceled": sandrunv1.RequestState_REQUEST_STATE_CANCELED, "expired": sandrunv1.RequestState_REQUEST_STATE_EXPIRED,
		"failed": sandrunv1.RequestState_REQUEST_STATE_FAILED,
	}
)

func sortStrings(s []string) { sort.Strings(s) }

func dur(d *durationpb.Duration) string {
	if d == nil {
		return ""
	}
	return d.AsDuration().String()
}
