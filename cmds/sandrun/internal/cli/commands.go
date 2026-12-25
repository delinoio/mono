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

// commandOperands names the required operands of each command that takes
// them, in order. With optionalSynopses it is the single source of the operand
// synopsis in the help text and the usage errors; positional also reads the
// operand count from it. A command that is in neither map takes no operands.
var commandOperands = map[string][]string{
	"api-key revoke":                     {"api-key-id"},
	"github runner-groups":               {"installation-id"},
	"github set-runner-group":            {"installation-id", "github-runner-group-id"},
	"github unlink":                      {"installation-id"},
	"integration delete":                 {"integration-id"},
	"integration get":                    {"integration-id"},
	"integration update":                 {"integration-id"},
	"member remove":                      {"user-id"},
	"member revoke-invite":               {"invitation-id"},
	"member set-role":                    {"user-id"},
	"org create":                         {"name"},
	"org delete":                         {"organization-id"},
	"org use":                            {"organization-id"},
	"org-settings set-dev-session-limit": {"limit"},
	"profile delete":                     {"profile-id"},
	"profile get":                        {"profile-id"},
	"profile update":                     {"profile-id"},
	"request cancel":                     {"request-id"},
	"request get":                        {"request-id"},
	"runner delete":                      {"runner-id"},
	"runner get":                         {"runner-id"},
	"session attach":                     {"session-id", "exec-id"},
	"session create":                     {"profile-name"},
	"session delete":                     {"session-id"},
	"session download":                   {"session-id", "guest-path", "local-path"},
	"session get":                        {"session-id"},
	"session pause":                      {"session-id"},
	"session resume":                     {"session-id"},
	"session wait":                       {"session-id"},
}

// optionalSynopses holds the synopses that are not a plain list of required
// operands. These commands check their operands themselves.
var optionalSynopses = map[string]string{
	// The guest command follows a "--" separator and takes its own arguments.
	"session exec": "<session-id> -- <command> [arguments]",
	"session sync": "<session-id> [<local-dir>]",
}

// commandUsage returns the usage synopsis of the named command, such as
// "sandrun session exec [flags] <session-id> -- <command> [arguments]".
func commandUsage(name string) string {
	usage := "sandrun " + name + " [flags]"
	if synopsis, ok := optionalSynopses[name]; ok {
		return usage + " " + synopsis
	}
	for _, n := range commandOperands[name] {
		usage += " <" + n + ">"
	}
	return usage
}

// positional parses fs and requires exactly the operands that commandOperands
// names for the command of fs.
func (a *app) positional(fs *flag.FlagSet, args []string) ([]string, error) {
	rest, err := a.parse(fs, args)
	if err != nil {
		return nil, err
	}
	if len(rest) != len(commandOperands[fs.Name()]) {
		return nil, usageErr("usage: %s", commandUsage(fs.Name()))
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
		"failed": sandrunv1.RequestState_REQUEST_STATE_FAILED, "pausing": sandrunv1.RequestState_REQUEST_STATE_PAUSING,
		"paused": sandrunv1.RequestState_REQUEST_STATE_PAUSED, "resume-queued": sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED,
		"resuming": sandrunv1.RequestState_REQUEST_STATE_RESUMING,
	}
)

func sortStrings(s []string) { sort.Strings(s) }

func dur(d *durationpb.Duration) string {
	if d == nil {
		return ""
	}
	return d.AsDuration().String()
}
