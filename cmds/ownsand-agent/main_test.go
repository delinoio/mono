// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/agent"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/identity"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
)

func TestRunConfigErrorUsesRunStateDirFlagGrammar(t *testing.T) {
	clearAgentEnv(t)
	t.Setenv(config.EnvLogLevel, "fixture-invalid-level")
	t.Setenv(config.EnvStateDir, "Fallback State")
	const stateDir = "Agent State"
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"direct", []string{"run", "--state-dir", stateDir}, stateDir},
		{"launcher", []string{"service", "launch", "run", "--no-color", "--state-dir=" + stateDir}, stateDir},
		{"last flag wins", []string{"run", "--state-dir=first", "-state-dir=" + stateDir}, stateDir},
		{"flag value is not another flag", []string{"run", "--name", "--state-dir=" + stateDir}, ""},
		{"positional argument ends flags", []string{"run", "operand", "--state-dir=" + stateDir}, ""},
		{"flag terminator", []string{"run", "--", "--state-dir=" + stateDir}, ""},
		{"no flag", []string{"run"}, ""},
		{"missing value", []string{"run", "--state-dir"}, ""},
		{"invalid flag follows state directory", []string{"run", "--state-dir=" + stateDir, "--unknown"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			called := false
			report := func(err error, dir string, _ io.Writer) int {
				called = true
				if !strings.Contains(config.RedactedError(err), config.EnvLogLevel) || dir != tc.want {
					t.Errorf("reported error %v, state directory %q, want log level error and %q", err, dir, tc.want)
				}
				return exitUsage
			}
			code := runWithConfigErrorHandler(tc.args, nil, io.Discard, &stderr, report)
			if code != exitUsage || !called || stderr.Len() != 0 {
				t.Fatalf("run = %d, called = %v, stderr = %q", code, called, stderr.String())
			}
		})
	}
}

// TestRunUsageErrorUsesConfigErrorHandler checks that an invalid `run` command
// line with a valid environment goes through the handler, with a diagnostic
// that holds no argument value, and that other commands and the interactive
// output do not change.
func TestRunUsageErrorUsesConfigErrorHandler(t *testing.T) {
	clearAgentEnv(t)
	t.Setenv(config.EnvStateDir, "Fallback State")
	for _, tc := range []struct {
		name       string
		args       []string
		wantDir    string
		wantDiag   string
		wantOutput string
	}{
		{"missing value", []string{"run", "--state-dir"}, "", "invalid run arguments: flag needs an argument: -state-dir", "flag needs an argument: -state-dir"},
		{"unknown flag", []string{"run", "--secret-token-value"}, "", "invalid run arguments: unknown flag", "flag provided but not defined: -secret-token-value"},
		{"invalid flag value", []string{"run", "--disk-gib=secret"}, "", "invalid run arguments: invalid flag value", "invalid value"},
		{"launcher", []string{"service", "launch", "run", "--state-dir=Agent State", "--unknown"}, "", "invalid run arguments: unknown flag", "flag provided but not defined: -unknown"},
		{"service manager", []string{"run", "--state-dir=Agent State", "--service-manager=secret-manager"}, "Agent State", "invalid run arguments: unknown service manager", `unknown service manager "secret-manager"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			var reported error
			var reportedDir string
			report := func(err error, dir string, w io.Writer) int {
				reported, reportedDir = err, dir
				printConfigError(w, err)
				return exitUsage
			}
			code := runWithConfigErrorHandler(tc.args, nil, io.Discard, &stderr, report)
			if code != exitUsage || reported == nil || reportedDir != tc.wantDir {
				t.Fatalf("run = %d, reported %v in %q, want %d in %q", code, reported, reportedDir, exitUsage, tc.wantDir)
			}
			if got := redactedConfigError(reported); got != tc.wantDiag {
				t.Errorf("diagnostic = %q, want %q", got, tc.wantDiag)
			}
			// The interactive output is the text that the flag package prints, once.
			if strings.Count(stderr.String(), tc.wantOutput) != 1 {
				t.Errorf("stderr = %q, want %q once", stderr.String(), tc.wantOutput)
			}
		})
	}
	t.Run("invalid environment wins", func(t *testing.T) {
		t.Setenv(config.EnvLogLevel, "fixture-invalid-level")
		var reported error
		report := func(err error, _ string, _ io.Writer) int { reported = err; return exitUsage }
		if code := runWithConfigErrorHandler([]string{"run", "--unknown"}, nil, io.Discard, io.Discard, report); code != exitUsage || !strings.Contains(redactedConfigError(reported), config.EnvLogLevel) {
			t.Fatalf("run = %d, reported %v", code, reported)
		}
	})
	t.Run("other commands", func(t *testing.T) {
		var stderr bytes.Buffer
		report := func(error, string, io.Writer) int { t.Error("handler called"); return exitUsage }
		if code := runWithConfigErrorHandler([]string{"status", "--unknown"}, nil, io.Discard, &stderr, report); code != exitUsage || strings.Count(stderr.String(), "flag provided but not defined: -unknown") != 1 {
			t.Fatalf("status = %d, stderr = %q", code, stderr.String())
		}
	})
}

func TestCommandUsageOmitsServiceManagerFlag(t *testing.T) { //nolint:paralleltest // Not parallel: clearAgentEnv changes the process environment.
	clearAgentEnv(t)
	hidden := strings.TrimPrefix(service.ManagerFlag, "--")
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"run help", []string{"run", "--help"}},
		{"run flag error", []string{"run", "--unknown-flag"}},
		{"run flag error after a set flag", []string{"run", "--state-dir", "set-before-error", "--unknown-flag"}},
		{"run error after the service manager", []string{"run", "--service-manager", "launchd", "--unknown-flag"}},
		{"status help", []string{"status", "--help"}},
		{"service print flag error", []string{"service", "print", "--unknown-flag"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			if code := run(tc.args, nil, &out, &errb); code != exitUsage {
				t.Fatalf("exit code = %d, want %d; stderr:\n%s", code, exitUsage, errb.String())
			}
			text := errb.String()
			if !strings.Contains(text, "Usage of ownsand-agent ") || !strings.Contains(text, "-state-dir") {
				t.Fatalf("usage missing:\n%s", text)
			}
			if strings.Contains(text, hidden) {
				t.Errorf("usage names the internal flag:\n%s", text)
			}
			if strings.Contains(text, `(default "set-before-error")`) {
				t.Errorf("usage shows a parsed value as the default:\n%s", text)
			}
		})
	}
}

func TestCLIEnrollmentOptions(t *testing.T) {
	clearAgentEnv(t)
	for _, args := range [][]string{
		{"enroll", "--browser", "--token-stdin"},
		{"enroll", "--browser", "--token-file", "unused"},
		{"enroll", "--token-stdin", "--token-file", "unused"},
	} {
		var stderr bytes.Buffer
		if code := run(args, nil, io.Discard, &stderr); code != exitUsage || !strings.Contains(stderr.String(), "choose only one") {
			t.Fatalf("conflicting options %v: %d %s", args, code, stderr.String())
		}
	}
	requireTrustedStatusFixture(t)
	t.Setenv(config.EnvStateDir, t.TempDir())
	cp := testcp.New(t)
	var out, stderr bytes.Buffer
	if code := run([]string{"enroll", "--token-stdin", "--no-color", "--api-url", cp.URL}, strings.NewReader(testcp.Token+"\n"), &out, &stderr); code != exitOK || !strings.Contains(out.String(), "Enrolled device") {
		t.Fatalf("token input: %d %s", code, stderr.String())
	}
}

func TestCLIEnrollStatusReset(t *testing.T) {
	// enroll opens the state store, which on Windows rejects a state directory
	// that a standard user owns; skip before the fixture runs it.
	requireTrustedStatusFixture(t)
	// Inherited OWNSAND_AGENT_* variables of the caller must not reach run.
	clearAgentEnv(t)
	cp := testcp.New(t)
	dir := t.TempDir()
	t.Setenv("OWNSAND_AGENT_STATE_DIR", dir)
	// The process runtime makes reset skip the host network cleanup, so that
	// the test never deletes tap devices or the nftables table of the machine
	// that runs it, whatever runtime the parent environment selects.
	t.Setenv("OWNSAND_AGENT_RUNTIME", "process")
	t.Setenv("NO_COLOR", "1")
	var out, errb bytes.Buffer
	if code := run([]string{"status"}, nil, &out, &errb); code != exitNotEnrolled {
		t.Fatalf("status before enroll: %d", code)
	}
	out.Reset()
	if code := run([]string{"enroll", "--api-url", cp.URL}, strings.NewReader(testcp.Token+"\n"), &out, &errb); code != exitOK {
		t.Fatalf("enroll: %d %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "Enrolled device") || strings.Contains(out.String()+errb.String(), testcp.Token) {
		t.Fatalf("enroll output %q / %q", out.String(), errb.String())
	}
	out.Reset()
	if code := run([]string{"status", "--no-color"}, nil, &out, &errb); code != exitOK || !strings.Contains(out.String(), "Enrollment: enrolled") || !strings.Contains(out.String(), cp.URL) {
		t.Fatalf("status: %d %q", code, out.String())
	}
	if code := run([]string{"reset"}, nil, &out, &errb); code != exitUsage {
		t.Fatalf("reset without --yes: %d", code)
	}
	out.Reset()
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitOK {
		t.Fatalf("reset: %d", code)
	}
	if code := run([]string{"status"}, nil, &out, &errb); code != exitNotEnrolled {
		t.Fatalf("status after reset: %d", code)
	}
	if code := run([]string{"enroll", "--api-url", cp.URL}, strings.NewReader(""), &out, &errb); code != exitUsage {
		t.Fatalf("enroll without token: %d", code)
	}
}

// Enrollment after a confirmed device removal that was not finished restores
// the state layout, so status reports the new identity with empty inventories
// before the agent service starts.
func TestCLIEnrollAfterConfirmedRemovalRestoresInventories(t *testing.T) {
	// enroll opens the state store, which on Windows rejects a state directory
	// that a standard user owns; skip before the fixture runs it.
	requireTrustedStatusFixture(t)
	clearAgentEnv(t)
	cp := testcp.New(t)
	dir := t.TempDir()
	t.Setenv("OWNSAND_AGENT_STATE_DIR", dir)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "process")
	t.Setenv("NO_COLOR", "1")
	var out, errb bytes.Buffer
	if code := run([]string{"enroll", "--api-url", cp.URL}, strings.NewReader(testcp.Token+"\n"), &out, &errb); code != exitOK {
		t.Fatalf("first enroll: %d %s", code, errb.String())
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateAgent(func(a *store.AgentState) error {
		a.Removal = store.RemovalRecord{NoticeReceived: true, CleanupDone: true, Confirmed: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"enroll", "--api-url", cp.URL}, strings.NewReader(testcp.Token+"\n"), &out, &errb); code != exitOK {
		t.Fatalf("enroll after the confirmed removal: %d %s", code, errb.String())
	}
	out.Reset()
	errb.Reset()
	code := run([]string{"status", "--no-color"}, nil, &out, &errb)
	if code != exitOK || !strings.Contains(out.String(), "Enrollment: enrolled") ||
		!strings.Contains(out.String(), "Sandboxes: 0 records\n") || !strings.Contains(out.String(), "Snapshots: 0\n") || errb.Len() != 0 {
		t.Fatalf("status after re-enrollment: %d %q / %q", code, out.String(), errb.String())
	}
}

func TestCLIEnrollRejectsMissingDeviceIDAndRetries(t *testing.T) {
	// enroll opens the state store, which on Windows rejects a state directory
	// that a standard user owns; skip before the fixture runs it.
	requireTrustedStatusFixture(t)
	clearAgentEnv(t)
	t.Setenv("NO_COLOR", "1")
	dir := t.TempDir()
	t.Setenv(config.EnvStateDir, dir)
	cp := testcp.New(t)
	cp.ConsumeEnrollToken()
	cp.OmitNextEnrollDeviceID()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const previousOrigin = "https://previous.example"
	removal := store.RemovalRecord{NoticeReceived: true, CleanupDone: true}
	if _, err := st.UpdateAgent(func(a *store.AgentState) error {
		a.APIURL = previousOrigin
		a.Removal = removal
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	args := []string{"enroll", "--api-url", cp.URL}
	code := run(args, strings.NewReader(testcp.Token+"\n"), &out, &errb)
	if code != exitError || strings.Contains(out.String(), "Enrolled") || !strings.Contains(errb.String(), "missing device ID") {
		t.Fatalf("incomplete enroll: exit %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	pending, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if pending.DeviceID != "" || pending.OrganizationID != "" {
		t.Fatal("incomplete response changed the pending identity")
	}
	key, err := identity.FromSeed(pending.PrivateKeySeed)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := st.LoadAgent()
	if err != nil {
		t.Fatal(err)
	}
	if saved.APIURL != previousOrigin || saved.Removal != removal {
		t.Fatalf("incomplete response changed saved origin or removal: %q, %+v", saved.APIURL, saved.Removal)
	}

	out.Reset()
	errb.Reset()
	badArgs := []string{"enroll", "--api-url", cp.URL + "#"}
	if code := run(badArgs, strings.NewReader(testcp.Token+"\n"), &out, &errb); code != exitError || !strings.Contains(errb.String(), "must not include a fragment") {
		t.Fatalf("invalid retry: exit %d, stderr %q", code, errb.String())
	}
	if got := cp.RequestCount(); got != 1 {
		t.Fatalf("control plane got %d requests after the invalid retry; want one from the first attempt", got)
	}

	out.Reset()
	errb.Reset()
	if code := run(args, strings.NewReader(testcp.Token+"\n"), &out, &errb); code != exitOK || !strings.Contains(out.String(), "Enrolled device") {
		t.Fatalf("retry enroll: exit %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	enrolled, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if enrolled.DeviceID == "" || enrolled.OrganizationID != testcp.OrganizationID || !bytes.Equal(enrolled.PrivateKeySeed, pending.PrivateKeySeed) {
		t.Fatal("retry did not finalize the pending identity")
	}
	keys := cp.EnrollPublicKeys()
	if len(keys) != 2 || !key.PublicKey().Equal(keys[0]) || !key.PublicKey().Equal(keys[1]) {
		t.Fatal("both requests must use the stored pending key")
	}
	saved, err = st.LoadAgent()
	if err != nil {
		t.Fatal(err)
	}
	if saved.APIURL != cp.URL || saved.Removal != (store.RemovalRecord{}) {
		t.Fatalf("successful retry did not update saved origin and removal: %q, %+v", saved.APIURL, saved.Removal)
	}
}

func TestCLIEnrollRejectsMissingOrganizationIDAndRetries(t *testing.T) {
	// enroll opens the state store, which on Windows rejects a state directory
	// that a standard user owns; skip before the fixture runs it.
	requireTrustedStatusFixture(t)
	clearAgentEnv(t)
	t.Setenv("NO_COLOR", "1")
	dir := t.TempDir()
	t.Setenv(config.EnvStateDir, dir)
	cp := testcp.New(t)
	cp.ConsumeEnrollToken()
	cp.OmitNextEnrollOrganizationID()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	args := []string{"enroll", "--api-url", cp.URL}
	code := run(args, strings.NewReader(testcp.Token+"\n"), &out, &errb)
	if code != exitError || strings.Contains(out.String(), "Enrolled") || !strings.Contains(errb.String(), "missing organization ID") {
		t.Fatalf("incomplete enroll: exit %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	pending, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if pending.DeviceID != "" || pending.OrganizationID != "" || pending.PrivateKeySeed == nil {
		t.Fatalf("incomplete response changed the pending identity: %+v", pending)
	}
	if saved, err := st.LoadAgent(); err == nil && saved.APIURL != "" {
		t.Fatalf("incomplete response saved the control plane origin %q", saved.APIURL)
	}

	out.Reset()
	errb.Reset()
	if code := run(args, strings.NewReader(testcp.Token+"\n"), &out, &errb); code != exitOK || !strings.Contains(out.String(), "Enrolled device") || !strings.Contains(out.String(), "in organization "+testcp.OrganizationID) {
		t.Fatalf("retry enroll: exit %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	enrolled, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if enrolled.DeviceID == "" || enrolled.OrganizationID != testcp.OrganizationID || !bytes.Equal(enrolled.PrivateKeySeed, pending.PrivateKeySeed) {
		t.Fatal("retry did not finalize the pending identity")
	}
}

func TestCLIEnrollRejectsInvalidURLBeforeCreatingIdentity(t *testing.T) {
	// enroll opens the state store, which on Windows rejects a state directory
	// that a standard user owns; skip before the fixture runs it.
	requireTrustedStatusFixture(t)
	clearAgentEnv(t)
	cp := testcp.New(t)
	for _, tc := range []struct {
		name, flagURL, envURL, reason string
	}{
		{"hostless flag", "https://:443", cp.URL, "requires a hostname"},
		{"out-of-range port in flag", "https://localhost:65536/control", cp.URL, "invalid control plane origin URL"},
		{"query in flag", cp.URL + "?source=setup", cp.URL, "must not include a query"},
		{"fragment in environment", "", cp.URL + "#setup", "must not include a fragment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(config.EnvAPIURL, tc.envURL)
			args := []string{"enroll", "--state-dir", dir}
			invalidURL := tc.envURL
			if tc.flagURL != "" {
				invalidURL = tc.flagURL
				args = append(args, "--api-url", invalidURL)
			}
			before := cp.RequestCount()
			var out, errb bytes.Buffer
			code := run(args, strings.NewReader(testcp.Token+"\n"), &out, &errb)
			if code != exitError || !strings.Contains(errb.String(), tc.reason) ||
				strings.Contains(errb.String(), invalidURL) || strings.Contains(out.String()+errb.String(), testcp.Token) {
				t.Fatalf("invalid enrollment: exit %d, stdout %q, stderr %q; want redacted %q error", code, out.String(), errb.String(), tc.reason)
			}
			if _, err := os.Stat(filepath.Join(dir, store.IdentityFile)); !os.IsNotExist(err) {
				t.Fatalf("identity file stat error = %v; want file to be absent", err)
			}
			if got := cp.RequestCount() - before; got != 0 {
				t.Fatalf("control plane got %d requests during invalid enrollment; want zero", got)
			}

			t.Setenv(config.EnvAPIURL, cp.URL)
			if code := run([]string{"enroll", "--state-dir", dir}, strings.NewReader(testcp.Token+"\n"), io.Discard, &errb); code != exitOK {
				t.Fatalf("retry with valid URL: exit %d, stderr %q", code, errb.String())
			}
		})
	}
}

func TestCLIOutputWrite(t *testing.T) { //nolint:paralleltest // Not parallel: clearAgentEnv changes the process environment.
	clearAgentEnv(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	definition, err := serviceDefinition(exe, "")
	if err != nil {
		t.Fatal(err)
	}

	writeErr := errors.New("stdout is full")
	for _, command := range []struct {
		name      string
		args      []string
		want      string
		operation string
	}{
		{"version", []string{"version"}, version.Version + "\n", "write version"},
		{"service print", []string{"service", "print"}, definition, "write service definition"},
	} {
		t.Run(command.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(command.args, nil, &stdout, &stderr); code != exitOK {
				t.Fatalf("exit code = %d, stderr = %q; want %d", code, stderr.String(), exitOK)
			}
			if got := stdout.String(); got != command.want {
				t.Errorf("stdout = %q; want %q", got, command.want)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q; want empty", stderr.String())
			}

			for _, accepted := range []int{0, 2} {
				t.Run("accepted-"+strconv.Itoa(accepted), func(t *testing.T) {
					stdout := &cliOutputErrorWriter{accept: accepted, err: writeErr}
					var stderr bytes.Buffer
					if code := run(command.args, nil, stdout, &stderr); code != exitError {
						t.Errorf("exit code = %d; want %d", code, exitError)
					}
					if got, want := stdout.output.String(), command.want[:accepted]; got != want {
						t.Errorf("stdout = %q; want accepted prefix %q", got, want)
					}
					if got, want := stderr.String(), "ownsand-agent: "+command.operation+": "+writeErr.Error()+"\n"; got != want {
						t.Errorf("stderr = %q; want %q", got, want)
					}
				})
			}
		})
	}
}

func TestCLIVersionIgnoresInvalidConfig(t *testing.T) {
	clearAgentEnv(t)
	t.Setenv("OWNSAND_AGENT_LOG_LEVEL", "info+1")
	for _, tc := range []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"version", []string{"version"}, exitOK, version.Version + "\n", ""},
		{"version bogus flag", []string{"version", "--bogus"}, exitUsage, "", "flag provided but not defined"},
		{"status", []string{"status"}, exitUsage, "", "ownsand-agent: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(tc.args, nil, &stdout, &stderr); code != tc.wantCode {
				t.Fatalf("exit code = %d, stderr = %q; want %d", code, stderr.String(), tc.wantCode)
			}
			if stdout.String() != tc.wantStdout {
				t.Errorf("stdout = %q; want %q", stdout.String(), tc.wantStdout)
			}
			if tc.wantStderr == "" && stderr.Len() != 0 {
				t.Errorf("stderr = %q; want empty", stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Errorf("stderr = %q; want it to contain %q", stderr.String(), tc.wantStderr)
			}
			if tc.name == "status" && !strings.Contains(stderr.String(), "OWNSAND_AGENT_LOG_LEVEL") {
				t.Errorf("stderr = %q; want the configuration error", stderr.String())
			}
		})
	}
}

func TestCLIVersionUsageIgnoresStateDirEnvironment(t *testing.T) {
	clearAgentEnv(t)
	dirs := []string{filepath.Join(t.TempDir(), "state-a"), filepath.Join(t.TempDir(), "state-b")}
	for _, args := range [][]string{{"version", "--help"}, {"version", "--bogus"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var usages []string
			for _, dir := range dirs {
				t.Setenv("OWNSAND_AGENT_STATE_DIR", dir)
				var stdout, stderr bytes.Buffer
				if code := run(args, nil, &stdout, &stderr); code != exitUsage {
					t.Fatalf("exit code = %d, stderr = %q; want %d", code, stderr.String(), exitUsage)
				}
				if stdout.Len() != 0 {
					t.Errorf("stdout = %q; want empty", stdout.String())
				}
				if strings.Contains(stderr.String(), dir) {
					t.Errorf("usage = %q; must not contain the state directory %q", stderr.String(), dir)
				}
				usages = append(usages, stderr.String())
			}
			if usages[0] != usages[1] {
				t.Errorf("usage differs between state directories:\n%q\n%q", usages[0], usages[1])
			}
			if !strings.Contains(usages[0], "-state-dir") {
				t.Errorf("usage = %q; want it to still describe the flags", usages[0])
			}
		})
	}
}

func TestCLIVersionAcceptsExplicitStateDir(t *testing.T) {
	clearAgentEnv(t)
	t.Setenv("OWNSAND_AGENT_STATE_DIR", filepath.Join(t.TempDir(), "ignored"))
	for _, args := range [][]string{
		{"version"},
		{"version", "--state-dir=/synthetic/explicit", "--"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, nil, &stdout, &stderr); code != exitOK {
			t.Fatalf("%v: exit code = %d, stderr = %q; want %d", args, code, stderr.String(), exitOK)
		}
		if got, want := stdout.String(), version.Version+"\n"; got != want {
			t.Errorf("%v: stdout = %q; want %q", args, got, want)
		}
		if stderr.Len() != 0 {
			t.Errorf("%v: stderr = %q; want empty", args, stderr.String())
		}
	}
}

type cliOutputErrorWriter struct {
	output bytes.Buffer
	accept int
	err    error
}

func (w *cliOutputErrorWriter) Write(p []byte) (int, error) {
	n, _ := w.output.Write(p[:min(w.accept, len(p))])
	return n, w.err
}

func TestCLIMisc(t *testing.T) {
	// Inherited OWNSAND_AGENT_* variables of the caller must not reach run.
	clearAgentEnv(t)
	var out, errb bytes.Buffer
	if code := run([]string{"version"}, nil, &out, &errb); code != exitOK || out.Len() == 0 {
		t.Fatal("version")
	}
	out.Reset()
	if code := run([]string{"service", "print"}, nil, &out, &errb); code != exitOK || !strings.Contains(out.String(), "run") {
		t.Fatalf("service print: %q", out.String())
	}
	if code := run(nil, nil, &out, &errb); code != exitUsage {
		t.Fatal("no command")
	}
	type statePathComponent struct{ name, path string }
	components := []statePathComponent{{"ordinary", "state"}}
	switch runtime.GOOS {
	case "linux":
		components = append(components, statePathComponent{"escaped", "percent%h"})
	case "darwin":
		components = append(components, statePathComponent{"escaped", "ampersand&state"})
	}
	for _, component := range components {
		t.Run("service-print-"+component.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), component.path)
			flagDir := filepath.Join(root, "from-flag")
			envDir := filepath.Join(root, "from-env")
			t.Setenv(config.EnvStateDir, envDir)
			for _, tc := range []struct {
				name string
				args []string
				want string
			}{
				{"explicit", []string{"service", "print", "--state-dir", flagDir}, flagDir},
				{"fallback", []string{"service", "print"}, envDir},
			} {
				t.Run(tc.name, func(t *testing.T) {
					var stdout, stderr bytes.Buffer
					if code := run(tc.args, nil, &stdout, &stderr); code != exitOK {
						t.Fatalf("service print exit code = %d, stderr = %q", code, stderr.String())
					}
					if err := checkServiceEnvironment(stdout.String(), config.EnvStateDir, tc.want); err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
	// Linux base images are not built by the agent, and an unknown guest
	// OS is a usage error; neither touches the state directory.
	for _, guestOS := range []string{"linux", "plan9"} {
		t.Run(guestOS, func(t *testing.T) {
			stateDir := filepath.Join(t.TempDir(), "state")
			var out, errb bytes.Buffer
			args := []string{"image", "build", "--os", guestOS, "--state-dir", stateDir}
			if code := run(args, nil, &out, &errb); code != exitUsage {
				t.Fatalf("image build exit code = %d, want %d (stderr: %q)", code, exitUsage, errb.String())
			}
			if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
				t.Fatalf("state path %q should be absent (stat error: %v)", stateDir, err)
			}
		})
	}
	t.Run("run without enrollment", func(t *testing.T) {
		// run opens the state store, which on Windows rejects a state
		// directory that a standard user owns, with the same exit code as a
		// failure that this case does not expect.
		requireTrustedStatusFixture(t)
		t.Setenv("OWNSAND_AGENT_STATE_DIR", t.TempDir())
		var out, errb bytes.Buffer
		if code := run([]string{"run"}, nil, &out, &errb); code != exitNotEnrolled {
			t.Fatalf("run without enrollment: %d (%q)", code, errb.String())
		}
		// Under launchd (hidden marker flag) a missing enrollment exits 0, so
		// that KeepAlive SuccessfulExit=false does not restart the agent; the
		// public exit code of plain `run` stays 3 (checked above).
		if code := run([]string{"run", "--service-manager", "launchd"}, nil, &out, &errb); code != exitOK {
			t.Fatalf("launchd run without enrollment: %d", code)
		}
	})
	t.Run("unknown service manager", func(t *testing.T) {
		t.Setenv("OWNSAND_AGENT_STATE_DIR", t.TempDir())
		var out, errb bytes.Buffer
		if code := run([]string{"run", "--service-manager", "bogus"}, nil, &out, &errb); code != exitUsage {
			t.Fatalf("unknown service manager: %d", code)
		}
	})
}

// A configuration that does not parse ends `run` with the usage exit code
// and the error on standard error; the test process is no Windows service,
// so the Windows build does not connect to the service control manager.
func TestRunWithInvalidConfiguration(t *testing.T) {
	// Inherited OWNSAND_AGENT_* variables of the caller must not reach run.
	clearAgentEnv(t)
	t.Setenv("OWNSAND_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("OWNSAND_AGENT_LOG_LEVEL", "bogus")
	var out, errb bytes.Buffer
	if code := run([]string{"run"}, nil, &out, &errb); code != exitUsage {
		t.Fatalf("run = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errb.String(), "invalid OWNSAND_AGENT_LOG_LEVEL") {
		t.Fatalf("stderr = %q", errb.String())
	}
}

func TestRunWithInvalidConfigurationControlPlaneURL(t *testing.T) {
	// enroll opens the state store, which on Windows rejects a state directory
	// that a standard user owns; skip before the fixture runs it.
	requireTrustedStatusFixture(t)
	clearAgentEnv(t)
	cp := testcp.New(t)
	dir := t.TempDir()
	t.Setenv(config.EnvStateDir, dir)
	t.Setenv(config.EnvRuntime, "process")
	t.Setenv(config.EnvGuestBinary, filepath.Join(dir, "missing-guest-binary"))
	if code := run([]string{"enroll", "--api-url", cp.URL}, strings.NewReader(testcp.Token+"\n"), io.Discard, io.Discard); code != exitOK {
		t.Fatalf("fixture enrollment: exit %d", code)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, saved, override, reason string
	}{
		{"saved URL", cp.URL + "#setup", "", "must not include a fragment"},
		{"out-of-range saved port", "https://localhost:65536/control", "", "invalid control plane origin URL"},
		{"overflowing port in environment override", cp.URL, "http://[::1]:18446744073709551616/control", "invalid control plane origin URL"},
		{"environment override", cp.URL, cp.URL + "?source=setup", "must not include a query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := st.UpdateAgent(func(a *store.AgentState) error {
				a.APIURL = tc.saved
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			t.Setenv(config.EnvAPIURL, tc.override)
			log, err := os.Create(filepath.Join(t.TempDir(), "agent.log"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			// The service writes structured startup diagnostics to os.Stderr.
			stderr := os.Stderr
			os.Stderr = log
			defer func() { os.Stderr = stderr }()
			code := run([]string{"run"}, nil, io.Discard, log)
			data, err := os.ReadFile(log.Name())
			if err != nil {
				t.Fatal(err)
			}
			output := string(data)
			invalidURL := tc.saved
			if tc.override != "" {
				invalidURL = tc.override
			}
			if code != exitError || !strings.Contains(output, "control plane client failed") ||
				!strings.Contains(output, tc.reason) || strings.Contains(output, invalidURL) || strings.Contains(output, cp.URL) ||
				strings.Contains(output, testcp.Token) || strings.Contains(output, "sandbox runtime unavailable") ||
				strings.Contains(output, config.EnvAPIURL) != (tc.override != "") {
				t.Fatalf("invalid run: exit %d, stderr %q; want redacted %q error", code, output, tc.reason)
			}
			if got := cp.RequestCount(); got != 1 {
				t.Fatalf("control plane got %d requests; want only the fixture enrollment", got)
			}
		})
	}
}

// TestStatusPrintsCapabilities checks the capability lines of `status`:
// every hypervisor check of the last capability report with its result and
// detail, and an unknown state before the first report.
func TestStatusPrintsCapabilities(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	printCapabilities(&out, agent.Status{}, colors{})
	if got := out.String(); got != "Capabilities: unknown (no capability report yet)\n" {
		t.Fatalf("before a report: %q", got)
	}
	out.Reset()
	at := time.Date(2026, 11, 22, 14, 25, 28, 0, time.Local)
	printCapabilities(&out, agent.Status{
		GuestOSes:  []string{"GUEST_OS_LINUX", "GUEST_OS_MACOS"},
		BaseImages: []string{"BASE_IMAGE_LINUX"},
		Checks: []agent.StatusCheck{
			{ID: "virtualization-entitlement", Passed: true, Detail: "the agent executable has the entitlement"},
			{ID: "macos-base-image", Detail: "the macOS base image is not built"},
			{ID: "outbound-network", Passed: true},
		},
		CapabilitiesAt: at,
	}, colors{})
	want := "Capabilities: guest OSes linux, macos; base images linux (reported 2026-11-22 14:25:28)\n" +
		"  virtualization-entitlement: passed (the agent executable has the entitlement)\n" +
		"  macos-base-image: failed (the macOS base image is not built)\n" +
		"  outbound-network: passed\n"
	if got := out.String(); got != want {
		t.Fatalf("status capabilities:\n%s\nwant:\n%s", got, want)
	}
	out.Reset()
	printCapabilities(&out, agent.Status{CapabilitiesAt: at}, colors{})
	if got := out.String(); !strings.Contains(got, "guest OSes none; base images none") {
		t.Fatalf("empty report: %q", got)
	}
}

// Only a missing identity file or an identity without a device ID means that
// the device is not enrolled (exit code 3, which service managers do not
// restart). An identity file that cannot be read or decoded is an error
// (exit code 1) with the cause in the output, so that the service manager
// restarts the agent and the operator sees why.
func TestIdentityReadFailureIsNotNotEnrolled(t *testing.T) {
	// Inherited OWNSAND_AGENT_* variables of the caller must not reach run.
	clearAgentEnv(t)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "process")
	t.Setenv("NO_COLOR", "1")
	cases := []struct {
		name      string
		setup     func(t *testing.T, path string)
		wantRun   int
		wantLD    int
		wantEnrol bool // the status output says "not enrolled"
	}{
		{
			name:      "missing",
			setup:     func(t *testing.T, path string) {},
			wantRun:   exitNotEnrolled,
			wantLD:    exitOK,
			wantEnrol: true,
		},
		{
			name: "pending identity without a device ID",
			setup: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte(`{"device_id":"","organization_id":"","private_key_seed":"AAAA"}`), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantRun:   exitNotEnrolled,
			wantLD:    exitOK,
			wantEnrol: true,
		},
		{
			name: "null",
			setup: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte("null\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantRun: exitError,
			wantLD:  exitError,
		},
		{
			name: "corrupt",
			setup: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte(`{"device_id": "dev`), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantRun: exitError,
			wantLD:  exitError,
		},
		{
			name: "directory",
			setup: func(t *testing.T, path string) {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			wantRun: exitError,
			wantLD:  exitError,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("OWNSAND_AGENT_STATE_DIR", dir)
			tc.setup(t, filepath.Join(dir, store.IdentityFile))
			var out, errb bytes.Buffer
			if code := run([]string{"status"}, nil, &out, &errb); code != tc.wantRun {
				t.Fatalf("status: %d, want %d (%q / %q)", code, tc.wantRun, out.String(), errb.String())
			}
			if got := strings.Contains(out.String(), "not enrolled"); got != tc.wantEnrol {
				t.Fatalf("status prints not enrolled = %v, want %v (%q)", got, tc.wantEnrol, out.String())
			}
			if !tc.wantEnrol && (!strings.HasPrefix(errb.String(), "ownsand-agent: ") || out.Len() != 0) {
				t.Fatalf("status error output %q / %q", out.String(), errb.String())
			}
			// status reads the files without a store check and needs no
			// privilege. run opens the store, which on Windows rejects a state
			// directory that a standard user owns, and that rejection has the
			// same exit code as the expected identity read errors.
			t.Run("run", func(t *testing.T) {
				requireTrustedStatusFixture(t)
				var out, errb bytes.Buffer
				// The agent writes its startup diagnostics to os.Stderr. The
				// exit code alone cannot tell the identity outcome from another
				// startup failure, so check the diagnostic too.
				log, err := os.Create(filepath.Join(t.TempDir(), "agent.log"))
				if err != nil {
					t.Fatal(err)
				}
				defer log.Close()
				stderr := os.Stderr
				os.Stderr = log
				defer func() { os.Stderr = stderr }()
				code := run([]string{"run"}, nil, &out, &errb)
				data, err := os.ReadFile(log.Name())
				if err != nil {
					t.Fatal(err)
				}
				wantDiagnostic := "read device identity failed"
				if tc.wantEnrol {
					wantDiagnostic = "the device is not enrolled"
				}
				if code != tc.wantRun || !strings.Contains(string(data), wantDiagnostic) {
					t.Fatalf("run: %d, want %d with diagnostic %q (%q / %q)", code, tc.wantRun, wantDiagnostic, errb.String(), data)
				}
				if code := run([]string{"run", "--service-manager", "launchd"}, nil, &out, &errb); code != tc.wantLD {
					t.Fatalf("launchd run: %d, want %d", code, tc.wantLD)
				}
			})
		})
	}
}

func TestCLIEnrollRejectsNullIdentity(t *testing.T) {
	// enroll opens the state store, which on Windows rejects a state directory
	// that a standard user owns; skip before the fixture runs it.
	requireTrustedStatusFixture(t)
	clearAgentEnv(t)
	cp := testcp.New(t)
	dir := t.TempDir()
	t.Setenv(config.EnvStateDir, dir)
	path := filepath.Join(dir, store.IdentityFile)
	const record = "null\n"
	if err := os.WriteFile(path, []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	code := run([]string{"enroll", "--api-url", cp.URL, "--no-color"}, strings.NewReader(testcp.Token+"\n"), io.Discard, &stderr)
	if code != exitError || !strings.Contains(stderr.String(), "decode identity.json: expected an identity object, got null") {
		t.Fatalf("enroll: %d, stderr = %q", code, stderr.String())
	}
	if got := cp.RequestCount(); got != 0 {
		t.Errorf("control plane received %d requests, want 0", got)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != record {
		t.Fatalf("identity = %q, err = %v, want %q", got, err, record)
	}
}

// A valid identity is enrolled: status reports it and exits 0.
func TestStatusWithValidIdentity(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	statusFixture(t)
	var out, errb bytes.Buffer
	if code := run([]string{"status", "--no-color"}, nil, &out, &errb); code != exitOK || !strings.Contains(out.String(), "Enrollment: enrolled (device dev-1, organization org-1)") {
		t.Fatalf("status: %d %q / %q", code, out.String(), errb.String())
	}
}

// statusFixture enrolls a device in a scratch state directory and returns the
// store, so a test can place a status.json of its choice.
func statusFixture(t *testing.T) *store.Store {
	t.Helper()
	// On Windows, skip before a store opens when the process cannot own it.
	requireTrustedStatusFixture(t)
	// Inherited OWNSAND_AGENT_* variables of the caller must not reach run.
	clearAgentEnv(t)
	dir := t.TempDir()
	t.Setenv("OWNSAND_AGENT_STATE_DIR", dir)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "process")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIdentity(&store.Identity{DeviceID: "dev-1", OrganizationID: "org-1", PrivateKeySeed: make([]byte, 32)}); err != nil {
		t.Fatal(err)
	}
	return st
}

// Before the first status report, connection and capabilities are unknown.
func TestStatusAbsentStatusFile(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	statusFixture(t)
	var out, errb bytes.Buffer
	code := run([]string{"status", "--no-color"}, nil, &out, &errb)
	const want = "\nConnection: unknown (the agent has not run)\nCapabilities: unknown (no capability report yet)\n"
	if code != exitOK || !strings.Contains(out.String(), want) || errb.Len() != 0 {
		t.Fatalf("status: %d %q / %q", code, out.String(), errb.String())
	}
}

func TestStatusValidStatusFile(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	tests := []struct {
		name             string
		snapshot         agent.Status
		wantCapabilities string
	}{
		{
			name: "with capability report",
			snapshot: agent.Status{
				GuestOSes:      []string{"GUEST_OS_LINUX", "GUEST_OS_MACOS"},
				BaseImages:     []string{"BASE_IMAGE_LINUX"},
				CapabilitiesAt: time.Date(2026, 11, 22, 14, 25, 28, 0, time.Local),
				Checks: []agent.StatusCheck{
					{ID: "virtualization-entitlement", Passed: true, Detail: "the agent executable has the entitlement"},
					{ID: "macos-base-image", Detail: "the macOS base image is not built"},
					{ID: "outbound-network", Passed: true},
				},
			},
			wantCapabilities: " guest OSes linux, macos; base images linux (reported 2026-11-22 14:25:28)\n" +
				"  virtualization-entitlement: passed (the agent executable has the entitlement)\n" +
				"  macos-base-image: failed (the macOS base image is not built)\n" +
				"  outbound-network: passed",
		},
		{
			name:             "without capability report",
			wantCapabilities: " unknown (no capability report yet)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := statusFixture(t)
			snapshot := tt.snapshot
			snapshot.Connected = true
			snapshot.AgentVersion = "1.2.3"
			snapshot.Runtime = "process"
			if err := st.SaveStatus(&snapshot); err != nil {
				t.Fatal(err)
			}

			var out, errb bytes.Buffer
			code := run([]string{"status", "--no-color"}, nil, &out, &errb)
			stdout := out.String()
			if code != exitOK || !strings.Contains(stdout, "Connection: connected") || !strings.Contains(stdout, "Agent: 1.2.3, runtime process") || strings.Contains(stdout, "has not run") || errb.Len() != 0 {
				t.Fatalf("status: %d %q / %q", code, stdout, errb.String())
			}
			_, rest, foundStart := strings.Cut(stdout, "\nCapabilities:")
			capabilities, _, foundEnd := strings.Cut(rest, "\nSandboxes:")
			if !foundStart || !foundEnd || capabilities != tt.wantCapabilities {
				t.Fatalf("stdout = %q; want capability section %q", stdout, "Capabilities:"+tt.wantCapabilities)
			}
		})
	}
}

func TestStatusControlPlaneURL(t *testing.T) {
	const enrollmentURL = "https://enrollment.example.test"
	const runtimeURL = "https://effective.example.test"
	const runtimeSnapshot = `{"api_url":"https://effective.example.test","connected":true,"updated_at":"2026-01-01T00:00:00Z"}`
	const connected = "connected (as of 2026-01-01 00:00:00)"
	// The sentinel stands for stored user information. It must never print.
	const userinfoSnapshot = `{"api_url":"https://user:sentinel-secret@effective.example.test:8443/prefix","connected":true,"updated_at":"2026-01-01T00:00:00Z"}`
	tests := []struct {
		name          string
		snapshot      string
		enrollmentURL string
		// removal writes an agent record with a removal notice, even when
		// enrollmentURL is empty.
		removal bool
		// wantURL is empty when no Control plane line must print.
		wantURL  string
		wantConn string
	}{
		{"runtime URL", runtimeSnapshot, enrollmentURL, true, runtimeURL, connected},
		{"runtime URL without enrollment URL", runtimeSnapshot, "", false, runtimeURL, connected},
		{"legacy snapshot", `{"connected":true,"updated_at":"2026-01-01T00:00:00Z"}`, enrollmentURL, true, "", connected},
		{"absent snapshot", "", enrollmentURL, true, enrollmentURL, "unknown (the agent has not run)"},
		{"empty snapshot URL omits the control plane", `{"api_url":"","connected":true,"updated_at":"2026-01-01T00:00:00Z"}`, enrollmentURL, true, "", connected},
		{"runtime URL with user information", userinfoSnapshot, enrollmentURL, false, "https://effective.example.test:8443/prefix", connected},
		{"ignore saved URL with user information", `{"api_url":"","connected":true,"updated_at":"2026-01-01T00:00:00Z"}`, "https://user:sentinel-secret@enrollment.example.test:8443/prefix", false, "", connected},
		{"absent snapshot with saved URL with user information", "", "https://sentinel-secret@enrollment.example.test", false, "https://enrollment.example.test", "unknown (the agent has not run)"},
		{"runtime URL with port and path prefix", `{"api_url":"https://effective.example.test:8443/prefix","connected":true,"updated_at":"2026-01-01T00:00:00Z"}`, enrollmentURL, false, "https://effective.example.test:8443/prefix", connected},
		{"no URL in either file", `{"connected":true,"updated_at":"2026-01-01T00:00:00Z"}`, "", false, "", connected},
		{"no URL in either file with a removal notice", `{"connected":true,"updated_at":"2026-01-01T00:00:00Z"}`, "", true, "", connected},
		{"no URL, absent snapshot and absent agent record", "", "", false, "", "unknown (the agent has not run)"},
		{"no URL, absent snapshot, removal notice", "", "", true, "", "unknown (the agent has not run)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := statusFixture(t)
			t.Setenv("OWNSAND_AGENT_API_URL", "https://shell.example.test")
			if tt.enrollmentURL != "" || tt.removal {
				if _, err := st.UpdateAgent(func(a *store.AgentState) error {
					a.APIURL = tt.enrollmentURL
					a.Removal.NoticeReceived = tt.removal
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if tt.snapshot != "" {
				if err := os.WriteFile(st.Path(store.StatusFile), []byte(tt.snapshot), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var out, errb bytes.Buffer
			if code := run([]string{"status", "--no-color"}, nil, &out, &errb); code != exitOK || errb.Len() != 0 {
				t.Fatalf("status: %d %q / %q", code, out.String(), errb.String())
			}
			got := out.String()
			if strings.Contains(got, "sentinel-secret") || strings.Contains(got, "@") {
				t.Fatalf("stdout = %q, must not contain user information", got)
			}
			wantLines := 1
			if tt.wantURL == "" {
				wantLines = 0
			}
			if strings.Count(got, "Control plane:") != wantLines || (wantLines == 1 && !strings.Contains(got, "Control plane: "+tt.wantURL+"\n")) || !strings.Contains(got, "Connection: "+tt.wantConn+"\n") {
				t.Fatalf("stdout = %q, want %d control plane line (%q) and connection %q", got, wantLines, tt.wantURL, tt.wantConn)
			}
			if hasRemoval := strings.Contains(got, "Removal: in progress\n"); hasRemoval != tt.removal {
				t.Fatalf("stdout = %q, removal line present = %v, want %v", got, hasRemoval, tt.removal)
			}
		})
	}
}

// A stored control plane URL that does not parse prints no Control plane line
// and never reaches the output, including the diagnostic on standard error.
func TestStatusControlPlaneURLUnparsable(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	st := statusFixture(t)
	if _, err := st.UpdateAgent(func(a *store.AgentState) error {
		a.APIURL = "https://user:sentinel-secret@bad host.example.test"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"status", "--no-color"}, nil, &out, &errb); code != exitOK {
		t.Fatalf("status: %d %q / %q", code, out.String(), errb.String())
	}
	if strings.Contains(out.String(), "Control plane:") || strings.Contains(out.String()+errb.String(), "sentinel-secret") {
		t.Fatalf("stdout = %q, stderr = %q", out.String(), errb.String())
	}
	if !strings.Contains(errb.String(), "not displayed") {
		t.Fatalf("stderr = %q, want a warning without the value", errb.String())
	}
}

// An invalid status record or a read error produces a diagnostic and exit 1.
// Both inventory counts still print.
func TestStatusUnreadableStatusFile(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	tests := map[string]func(t *testing.T, path string){
		"null": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"malformed": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"truncated": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`{"connected": tr`), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"directory": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			st := statusFixture(t)
			setup(t, st.Path(store.StatusFile))
			var out, errb bytes.Buffer
			code := run([]string{"status", "--no-color"}, nil, &out, &errb)
			if code != exitError {
				t.Fatalf("status exit code = %d, want %d (%q / %q)", code, exitError, out.String(), errb.String())
			}
			if !strings.Contains(errb.String(), "ownsand-agent: read status.json:") {
				t.Fatalf("stderr = %q, want a read status.json diagnostic", errb.String())
			}
			if strings.Contains(out.String(), "Connection:") || strings.Contains(out.String(), "Capabilities:") {
				t.Fatalf("stdout = %q, must not report connection state or capabilities", out.String())
			}
			if !strings.Contains(out.String(), "Sandboxes: 0 records") || !strings.Contains(out.String(), "Snapshots: 0") {
				t.Fatalf("stdout = %q, want the other sections", out.String())
			}
		})
	}
}

func TestStatusOutputWrite(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	const wantDiagnostic = "ownsand-agent: write status: stdout is full\n"
	args := []string{"status", "--no-color"}
	writeErr := errors.New("stdout is full")
	st := statusFixture(t)

	t.Run("first write", func(t *testing.T) {
		stdout := &cliOutputErrorWriter{err: writeErr}
		var stderr bytes.Buffer
		code := run(args, nil, stdout, &stderr)
		if code != exitError || stdout.output.Len() != 0 || stderr.String() != wantDiagnostic {
			t.Fatalf("status: exit %d, stdout %q, stderr %q", code, stdout.output.String(), stderr.String())
		}
	})

	at := time.Date(2026, 11, 22, 14, 25, 28, 0, time.UTC)
	if err := st.SaveStatus(&agent.Status{
		Connected:      true,
		UpdatedAt:      at,
		APIURL:         "https://ownsand.example.com",
		AgentVersion:   "1.2.3",
		Runtime:        "process",
		UpdateState:    "available",
		UpdateTarget:   "1.2.4",
		GuestOSes:      []string{"GUEST_OS_LINUX"},
		BaseImages:     []string{"BASE_IMAGE_LINUX"},
		CapabilitiesAt: at,
		Checks:         []agent.StatusCheck{{ID: "outbound-network", Passed: true, Detail: "available"}},
	}); err != nil {
		t.Fatal(err)
	}
	const wantReport = "Enrollment: enrolled (device dev-1, organization org-1)\n" +
		"Control plane: https://ownsand.example.com\n" +
		"Connection: connected (as of 2026-11-22 14:25:28)\n" +
		"Agent: 1.2.3, runtime process\n" +
		"Update: available 1.2.4\n" +
		"Capabilities: guest OSes linux; base images linux (reported 2026-11-22 14:25:28)\n" +
		"  outbound-network: passed (available)\n" +
		"Sandboxes: 0 records\n" +
		"Snapshots: 0\n"
	var stdout, stderr bytes.Buffer
	if code := run(args, nil, &stdout, &stderr); code != exitOK || stdout.String() != wantReport || stderr.Len() != 0 {
		t.Fatalf("status: exit %d, stdout %q, stderr %q; want exit 0, stdout %q and empty stderr", code, stdout.String(), stderr.String(), wantReport)
	}

	for _, prefix := range []string{"Capabilities:", "  outbound-network:", "Snapshots:"} {
		t.Run(strings.TrimSpace(prefix), func(t *testing.T) {
			stdout := &statusLineErrorWriter{prefix: prefix, err: writeErr}
			var stderr bytes.Buffer
			code := run(args, nil, stdout, &stderr)
			wantPrefix, _, _ := strings.Cut(wantReport, prefix)
			if code != exitError || stdout.output.String() != wantPrefix || stderr.String() != wantDiagnostic {
				t.Fatalf("status: exit %d, stdout %q, stderr %q; want exit 1, stdout %q and stderr %q", code, stdout.output.String(), stderr.String(), wantPrefix, wantDiagnostic)
			}
		})
	}

	t.Run("with an inventory read error", func(t *testing.T) {
		if err := os.Remove(st.Path(store.SnapshotsDir)); err != nil {
			t.Fatal(err)
		}
		stdout := &cliOutputErrorWriter{err: writeErr}
		var stderr bytes.Buffer
		code := run(args, nil, stdout, &stderr)
		if code != exitError || !strings.Contains(stderr.String(), "ownsand-agent: read snapshots:") ||
			strings.Count(stderr.String(), wantDiagnostic) != 1 {
			t.Fatalf("status: exit %d, stderr %q; want exit 1 and both diagnostics", code, stderr.String())
		}
	})
}

type statusLineErrorWriter struct {
	output bytes.Buffer
	prefix string
	err    error
}

func (w *statusLineErrorWriter) Write(p []byte) (int, error) {
	if w.prefix != "" && bytes.HasPrefix(p, []byte(w.prefix)) {
		w.prefix = ""
		return 0, w.err
	}
	return w.output.Write(p)
}

// Readable inventories keep their counts and exit 0, and only directory
// entries count as snapshots.
func TestStatusInventoryCounts(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	st := statusFixture(t)
	for _, name := range []string{"a.json", "b.json"} {
		if err := os.WriteFile(st.Path(store.SandboxesDir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(st.Path(store.SnapshotsDir, "snap-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.Path(store.SnapshotsDir, "stray-file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"status", "--no-color"}, nil, &out, &errb)
	if code != exitOK || !strings.Contains(out.String(), "Sandboxes: 2 records") || !strings.Contains(out.String(), "Snapshots: 1\n") || errb.Len() != 0 {
		t.Fatalf("status: %d %q / %q", code, out.String(), errb.String())
	}
}

func TestStatusDamagedOrMissingInventory(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	for _, tc := range []struct {
		inventory      string
		wantSandbox    string
		wantSnapshot   string
		wantDiagnostic string
	}{
		{store.SandboxesDir, "Sandboxes: unavailable (", "Snapshots: 1\n", "ownsand-agent: read sandbox records:"},
		{store.SnapshotsDir, "Sandboxes: 1 records\n", "Snapshots: unavailable\n", "ownsand-agent: read snapshots:"},
	} {
		for _, asFile := range []bool{true, false} {
			name := tc.inventory + "/missing"
			if asFile {
				name = tc.inventory + "/file"
			}
			t.Run(name, func(t *testing.T) {
				st := statusFixture(t)
				if err := st.SaveStatus(agent.Status{Connected: true}); err != nil {
					t.Fatal(err)
				}
				if err := st.SaveSandbox("sandbox", struct{}{}); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(st.Path(store.SnapshotsDir, "snapshot"), 0o700); err != nil {
					t.Fatal(err)
				}
				path := st.Path(tc.inventory)
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
				const contents = "damaged inventory"
				if asFile {
					if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				var out, errb bytes.Buffer
				code := run([]string{"status", "--no-color"}, nil, &out, &errb)
				if code != exitError || !strings.HasPrefix(errb.String(), tc.wantDiagnostic) {
					t.Fatalf("status: %d %q / %q", code, out.String(), errb.String())
				}
				for _, want := range []string{
					"Enrollment: enrolled (device dev-1, organization org-1)",
					"Connection: connected",
					tc.wantSandbox,
					tc.wantSnapshot,
				} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("stdout = %q, want %q", out.String(), want)
					}
				}
				if asFile {
					data, err := os.ReadFile(path)
					if err != nil || string(data) != contents {
						t.Errorf("inventory file = %q, %v, want %q", data, err, contents)
					}
				} else if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Errorf("inventory lookup = %v, want a missing path", err)
				}
			})
		}
	}
}

func TestStatusMissingStateDirectory(t *testing.T) {
	clearAgentEnv(t)
	dir := filepath.Join(t.TempDir(), "missing")
	t.Setenv("OWNSAND_AGENT_STATE_DIR", dir)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "process")
	var out, errb bytes.Buffer
	code := run([]string{"status", "--no-color"}, nil, &out, &errb)
	if code != exitNotEnrolled || out.String() != "Enrollment: not enrolled\n" || errb.Len() != 0 {
		t.Fatalf("status: %d %q / %q", code, out.String(), errb.String())
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("state directory lookup = %v, want a missing path", err)
	}
}

func TestRunAndStatusUsePhysicalStateDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix state path semantics")
	}
	clearAgentEnv(t)
	t.Setenv(config.EnvRuntime, "process")
	root := t.TempDir()
	target := filepath.Join(root, "physical", "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join("physical", "target"), link); err != nil {
		t.Fatal(err)
	}
	configured := link + "/../state/nested"
	physical := filepath.Join(root, "physical", "state", "nested")

	invoke := func(command, dir string, wantCode int) string {
		t.Helper()
		var out, errb bytes.Buffer
		if code := run([]string{command, "--state-dir", dir, "--no-color"}, nil, &out, &errb); code != wantCode || errb.Len() != 0 {
			t.Fatalf("%s with %s: exit %d, stdout %q, stderr %q", command, dir, code, out.String(), errb.String())
		}
		return out.String()
	}
	if report := invoke("status", configured, exitNotEnrolled); report != "Enrollment: not enrolled\n" {
		t.Fatalf("status before startup = %q", report)
	}
	if _, err := os.Lstat(filepath.Dir(physical)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("physical state before startup: %v, want missing path", err)
	}

	invoke("run", configured, exitNotEnrolled)
	if _, err := os.Stat(filepath.Join(physical, store.SnapshotsDir)); err != nil {
		t.Fatalf("initialized state: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "state")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lexical state: %v, want missing path", err)
	}
	st, err := store.Open(physical)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIdentity(&store.Identity{DeviceID: "fixture-device", OrganizationID: "fixture-org", PrivateKeySeed: make([]byte, 32)}); err != nil {
		t.Fatal(err)
	}
	if got, want := invoke("status", configured, exitOK), invoke("status", physical, exitOK); got != want {
		t.Fatalf("configured status = %q, physical status = %q", got, want)
	}
}

// The run path stops at an agent.json that holds a top-level null, before it
// constructs the control plane client, also when an API URL override is set.
// The override here is invalid on purpose: an agent that went on to build the
// client would report that error instead. The file is never rewritten.
func TestRunStopsAtNullAgentStateWithAPIURLOverride(t *testing.T) {
	st := statusFixture(t)
	t.Setenv(config.EnvAPIURL, "http://127.0.0.1:1/control?source=setup")
	path := st.Path(store.AgentFile)
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(t.TempDir(), "agent.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	// The service writes structured startup diagnostics to os.Stderr.
	stderr := os.Stderr
	os.Stderr = log
	defer func() { os.Stderr = stderr }()
	code := run([]string{"run"}, nil, io.Discard, log)
	data, err := os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	output := string(data)
	if code != exitError || !strings.Contains(output, "read agent state failed") ||
		!strings.Contains(output, "expected an agent object, got null") ||
		strings.Contains(output, "control plane client failed") {
		t.Fatalf("run: exit %d, stderr %q; want the agent state read error and no control plane client", code, output)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != "null" {
		t.Fatalf("agent.json = %q, %v; want it unchanged", after, err)
	}
}

// A sandbox record that cannot be read makes the count unavailable: the
// partial count of the records read before it is not shown, the diagnostic
// names the sandbox inventory, the snapshot count still prints and the exit
// code is 1.
func TestStatusUnreadableSandboxRecord(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	st := statusFixture(t)
	if err := os.WriteFile(st.Path(store.SandboxesDir, "a.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A dangling symlink lists as a file but fails to read. Creating a
	// symlink needs a privilege on Windows, so the case is skipped there
	// when the system refuses.
	if err := os.Symlink(filepath.Join(st.Path(store.SandboxesDir), "missing-target"), st.Path(store.SandboxesDir, "b.json")); err != nil {
		t.Skipf("cannot create a symlink on this system: %v", err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"status", "--no-color"}, nil, &out, &errb)
	if code != exitError {
		t.Fatalf("status exit code = %d, want %d (%q / %q)", code, exitError, out.String(), errb.String())
	}
	stdout := out.String()
	var sandboxLines []string
	for line := range strings.SplitSeq(stdout, "\n") {
		if strings.HasPrefix(line, "Sandboxes:") {
			sandboxLines = append(sandboxLines, line)
		}
	}
	if len(sandboxLines) != 1 || !strings.HasPrefix(sandboxLines[0], "Sandboxes: unavailable (") {
		t.Fatalf("stdout = %q, want exactly one Sandboxes: line with an unavailable count", stdout)
	}
	if !strings.Contains(stdout, "Snapshots: 0\n") {
		t.Fatalf("stdout = %q, want the snapshot count", stdout)
	}
	if !strings.Contains(errb.String(), "ownsand-agent: read sandbox records:") {
		t.Fatalf("stderr = %q, want a read sandbox records diagnostic", errb.String())
	}
}

func TestStatusRejectsMalformedSandboxRecord(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	for _, contents := range []string{"{", "null"} {
		t.Run(contents, func(t *testing.T) {
			st := statusFixture(t)
			if err := st.SaveSandbox("a", struct{}{}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(st.Path(store.SandboxesDir, "b.json"), []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errb bytes.Buffer
			code := run([]string{"status", "--no-color"}, nil, &out, &errb)
			if code != exitError || !strings.Contains(out.String(), "Sandboxes: unavailable (") ||
				!strings.Contains(out.String(), "Snapshots: 0\n") ||
				!strings.Contains(errb.String(), "ownsand-agent: read sandbox records: store: decode sandbox record b.json:") {
				t.Fatalf("status with malformed sandbox record: %d %q / %q", code, out.String(), errb.String())
			}
		})
	}
}

// TestReadOnlyCommandOperands covers the flags-only commands: a stray operand
// before flags, after flags or after `--` is a usage error before the handler
// runs, and a final `--` stays valid.
func TestReadOnlyCommandOperands(t *testing.T) {
	clearAgentEnv(t)
	for _, cmd := range [][]string{{"status"}, {"service", "print"}, {"version"}} {
		name := strings.Join(cmd, " ")
		for _, tc := range []struct {
			name  string
			args  []string
			first string
		}{
			{"leading operand", []string{"stray", "--no-color"}, "stray"},
			{"trailing operand", []string{"--no-color", "extra", "another"}, "extra"},
			{"operand after terminator", []string{"--", "extra"}, "extra"},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				t.Setenv(config.EnvStateDir, filepath.Join(t.TempDir(), "state"))
				var stdout, stderr bytes.Buffer
				args := append(append([]string{}, cmd...), tc.args...)
				want := fmt.Sprintf("ownsand-agent: %s: unexpected argument %q\n", name, tc.first)
				if code := run(args, nil, &stdout, &stderr); code != exitUsage || stdout.Len() != 0 || stderr.String() != want {
					t.Errorf("run(%v) = %d, stdout = %q, stderr = %q; want exit %d, empty stdout, stderr = %q", args, code, stdout.String(), stderr.String(), exitUsage, want)
				}
			})
		}
		t.Run(name+"/final terminator", func(t *testing.T) {
			t.Setenv(config.EnvStateDir, filepath.Join(t.TempDir(), "state"))
			var stdout, stderr bytes.Buffer
			args := append(append([]string{}, cmd...), "--no-color", "--")
			code := run(args, nil, &stdout, &stderr)
			if code == exitUsage || strings.Contains(stderr.String(), "unexpected argument") {
				t.Errorf("run(%v) = %d, stderr = %q; want the command to run", args, code, stderr.String())
			}
		})
	}
}

// TestStatefulCommandOperands covers `enroll`, `service install`,
// `service prepare`, `run` and `service launch run`: a stray operand before flags, after flags or after `--`
// is a usage error before the handler touches the state directory, the
// enrollment token, the service manager or the Windows launcher, and a flag after the operand is not
// silently ignored.
func TestStatefulCommandOperands(t *testing.T) {
	clearAgentEnv(t)
	for _, cmd := range [][]string{{"enroll"}, {"service", "install"}, {"service", "prepare"}, {"run"}, {"service", "launch", "run"}} {
		name := strings.Join(cmd, " ")
		wantName := name
		if len(cmd) == 3 {
			// The launcher form shares the handler of `run`.
			wantName = "run"
		}
		for _, tc := range []struct {
			name  string
			args  []string
			first string
		}{
			{"leading operand", []string{"stray", "--state-dir=ignored"}, "stray"},
			{"trailing operand", []string{"--no-color", "extra", "another"}, "extra"},
			{"operand after terminator", []string{"--", "extra"}, "extra"},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				state := filepath.Join(t.TempDir(), "state")
				t.Setenv(config.EnvStateDir, state)
				var stdout, stderr bytes.Buffer
				var reported error
				var reportedDir string
				report := func(err error, dir string, w io.Writer) int {
					reported, reportedDir = err, dir
					printConfigError(w, err)
					return exitUsage
				}
				args := append(append([]string{}, cmd...), tc.args...)
				// A token on standard input proves that enroll rejects the operand
				// before it reads the token.
				stdin := strings.NewReader("token-that-must-stay-unread\n")
				want := fmt.Sprintf("ownsand-agent: %s: unexpected argument %q\n", wantName, tc.first)
				code := runWithConfigErrorHandler(args, stdin, &stdout, &stderr, report)
				if code != exitUsage || stdout.Len() != 0 || stderr.String() != want {
					t.Errorf("run(%v) = %d, stdout = %q, stderr = %q; want exit %d, empty stdout, stderr = %q", args, code, stdout.String(), stderr.String(), exitUsage, want)
				}
				if stdin.Len() == 0 {
					t.Error("the command read standard input")
				}
				if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("state directory %q exists or is unreadable: %v", state, err)
				}
				if wantName == "run" {
					if reported == nil || reportedDir != "" {
						t.Fatalf("run reported %v in %q, want a usage error with no explicit state directory", reported, reportedDir)
					}
					const wantDiag = "invalid run arguments: unexpected argument"
					if got := redactedConfigError(reported); got != wantDiag {
						t.Errorf("diagnostic = %q, want %q", got, wantDiag)
					}
				} else if reported != nil {
					t.Errorf("handler reported %v for %q", reported, name)
				}
			})
		}
	}
	t.Run("run keeps the explicit state directory", func(t *testing.T) {
		var reportedDir string
		report := func(_ error, dir string, _ io.Writer) int { reportedDir = dir; return exitUsage }
		args := []string{"run", "--state-dir=Agent State", "stray"}
		if code := runWithConfigErrorHandler(args, nil, io.Discard, io.Discard, report); code != exitUsage || reportedDir != "Agent State" {
			t.Fatalf("run = %d in %q, want %d in %q", code, reportedDir, exitUsage, "Agent State")
		}
	})
	t.Run("final terminator", func(t *testing.T) {
		state := filepath.Join(t.TempDir(), "state")
		t.Setenv(config.EnvStateDir, state)
		var stdout, stderr bytes.Buffer
		code := run([]string{"enroll", "--no-color", "--"}, strings.NewReader("\n"), &stdout, &stderr)
		if strings.Contains(stderr.String(), "unexpected argument") || !strings.Contains(stderr.String(), "the enrollment token is empty") {
			t.Errorf("enroll = %d, stderr = %q; want the command to run", code, stderr.String())
		}
	})
	t.Run("valid launcher setup", func(t *testing.T) {
		// On Windows these commands change the host, so only the stub of the
		// other platforms shows that valid arguments reach the handler.
		if runtime.GOOS == "windows" {
			t.Skip("launcher setup changes the host on Windows")
		}
		const want = "ownsand-agent: service launcher setup is available only on Windows\n"
		for _, args := range [][]string{{"service", "prepare"}, {"service", "prepare", "--no-color", "--"}} {
			var stdout, stderr bytes.Buffer
			code := run(args, nil, &stdout, &stderr)
			if code != exitUsage || stdout.Len() != 0 || stderr.String() != want {
				t.Errorf("run(%v) = %d, stdout = %q, stderr = %q; want the handler to run", args, code, stdout.String(), stderr.String())
			}
		}
	})
}

func TestServiceMigrateIsUnknown(t *testing.T) { //nolint:paralleltest // Not parallel: clearAgentEnv changes the process environment.
	clearAgentEnv(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"service", "migrate"}, nil, &stdout, &stderr); code != exitUsage || stdout.Len() != 0 || stderr.String() != usage || strings.Contains(usage, "service migrate") {
		t.Fatalf("service migrate: %d, %q, %q", code, stdout.String(), stderr.String())
	}
}

func TestImageBuildArguments(t *testing.T) {
	clearAgentEnv(t)
	const invalidResource = "ownsand-agent: imagebuild: --disk-gib, --cpus and --memory-mib must not be negative\n"
	for _, tc := range []struct {
		name   string
		args   []string
		stderr string
	}{
		{"leading operand", []string{"macos", "--disk-gib", "100"}, "ownsand-agent: image build: unexpected argument \"macos\"\n"},
		{"trailing operand", []string{"--os", "macos", "--disk-gib", "100", "extra", "another"}, "ownsand-agent: image build: unexpected argument \"extra\"\n"},
		{"operand after terminator", []string{"--os", "macos", "--", "extra"}, "ownsand-agent: image build: unexpected argument \"extra\"\n"},
		{"flags only", []string{"--os", "macos", "--disk-gib", "-1"}, invalidResource},
		{"final terminator", []string{"--os", "macos", "--disk-gib", "-1", "--"}, invalidResource},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			state := filepath.Join(dir, "state")
			const sentinel = "existing state sentinel"
			if err := os.WriteFile(state, []byte(sentinel), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv(config.EnvStateDir, state)

			var stdout, stderr bytes.Buffer
			args := append([]string{"image", "build"}, tc.args...)
			if code := run(args, nil, &stdout, &stderr); code != exitUsage || stdout.Len() != 0 || stderr.String() != tc.stderr {
				t.Errorf("run(%v) = %d, stdout = %q, stderr = %q; want exit %d, empty stdout, stderr = %q", args, code, stdout.String(), stderr.String(), exitUsage, tc.stderr)
			}
			if data, err := os.ReadFile(state); err != nil || string(data) != sentinel {
				t.Errorf("state sentinel = %q, %v; want %q", data, err, sentinel)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "state" {
				t.Errorf("state parent entries = %v; want only the sentinel", entries)
			}
		})
	}
}

// TestImageBuildResourceRanges runs the real flag parser: a value that does
// not fit the conversion to bytes or to a 32-bit vCPU count is a usage error
// that names its flag, for both guest OS values, and no state is created.
func TestImageBuildResourceRanges(t *testing.T) { //nolint:paralleltest // Not parallel: clearAgentEnv changes the process environment.
	// Inherited OWNSAND_AGENT_* variables of the caller must not reach run.
	clearAgentEnv(t)
	big := func(v uint64) string { return strconv.FormatUint(v, 10) }
	tests := []struct {
		flag, value string
	}{
		{"--disk-gib", big(1 << 33)},
		{"--disk-gib", big(1 << 34)},
		{"--disk-gib", big(1<<34 + 64)},
		{"--disk-gib", big(math.MaxInt64)},
		{"--cpus", big(math.MaxInt32 + 1)},
		{"--cpus", big(1 << 32)},
		{"--cpus", big(1<<32 + 4)},
		{"--memory-mib", big(1 << 43)},
		{"--memory-mib", big(1 << 44)},
		{"--memory-mib", big(math.MaxInt64)},
	}
	if strconv.IntSize < 64 {
		// An int flag cannot hold the 64-bit values, and the flag parser
		// rejects them before the range check.
		tests = tests[:4]
		tests = append(tests, struct{ flag, value string }{"--memory-mib", big(1 << 44)})
	}
	for _, guest := range []string{"macos", "windows"} {
		for _, tc := range tests {
			stateDir := filepath.Join(t.TempDir(), "state")
			var out, errb bytes.Buffer
			args := []string{"image", "build", "--os", guest, "--state-dir", stateDir, tc.flag, tc.value}
			if code := run(args, nil, &out, &errb); code != exitUsage {
				t.Fatalf("%v: exit %d, stderr %q", args, code, errb.String())
			}
			if !strings.Contains(errb.String(), tc.flag+" "+tc.value) {
				t.Fatalf("%v: stderr %q does not name the flag and value", args, errb.String())
			}
			if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
				t.Fatalf("%v: the state directory exists (%v)", args, err)
			}
		}
	}
}

func TestValidateImageResources(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		f    imageBuildFlags
		want int32
	}{
		{"defaults", imageBuildFlags{}, 0},
		{"four", imageBuildFlags{cpus: 4, diskGiB: 8589934591, memoryMiB: 1<<43 - 1}, 4},
		{"largest", imageBuildFlags{cpus: math.MaxInt32}, math.MaxInt32},
	} {
		if got, err := validateImageResources(tc.f); err != nil || got != tc.want {
			t.Fatalf("%s: got %d, %v", tc.name, got, err)
		}
	}
	if _, err := validateImageResources(imageBuildFlags{cpus: -1}); err == nil {
		t.Fatal("negative cpus accepted")
	}
	if strconv.IntSize == 64 {
		for _, cpus := range []int64{1 << 31, 1 << 32, 1<<32 + 4} {
			_, err := validateImageResources(imageBuildFlags{cpus: int(cpus)})
			if err == nil || !strings.Contains(err.Error(), "--cpus") {
				t.Fatalf("cpus %d: %v", cpus, err)
			}
		}
	}
}

// An absent agent.json is not an error, but an agent.json that cannot be read
// or decoded is: status still prints every readable section and exits with 1.
func TestStatusAgentStateFile(t *testing.T) { //nolint:paralleltest // Not parallel: statusFixture changes the process environment.
	tests := []struct {
		name      string
		place     func(t *testing.T, path string)
		wantErr   bool
		wantStder string
	}{
		{name: "absent", place: func(*testing.T, string) {}},
		{
			name: "malformed JSON",
			place: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr:   true,
			wantStder: "ownsand-agent: read agent.json: ",
		},
		{
			name: "directory",
			place: func(t *testing.T, path string) {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			wantErr:   true,
			wantStder: "ownsand-agent: read agent.json: ",
		},
		{
			// A top-level null is not an empty state: it is an error.
			name: "null",
			place: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr:   true,
			wantStder: "ownsand-agent: read agent.json: store: decode agent.json: expected an agent object, got null",
		},
		{
			name: "empty object",
			place: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := statusFixture(t)
			if err := st.SaveStatus(&agent.Status{
				APIURL: "https://effective.example.test", Connected: true,
				AgentVersion: "1.2.3", Runtime: "process", UpdatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			}); err != nil {
				t.Fatal(err)
			}
			path := st.Path(store.AgentFile)
			tt.place(t, path)
			before, beforeErr := os.Lstat(path)

			var out, errb bytes.Buffer
			code := run([]string{"status", "--no-color"}, nil, &out, &errb)
			stdout := out.String()
			for _, want := range []string{
				"Enrollment: enrolled (device dev-1, organization org-1)",
				"Control plane: https://effective.example.test",
				"Connection: connected",
				"Sandboxes: 0 records",
				"Snapshots: 0",
			} {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q; want it to contain %q", stdout, want)
				}
			}
			if tt.wantErr {
				if code != exitError || !strings.HasPrefix(errb.String(), tt.wantStder) || strings.Count(errb.String(), "\n") != 1 {
					t.Fatalf("status: %d / stderr %q; want exit %d and one %q line", code, errb.String(), exitError, tt.wantStder)
				}
			} else if code != exitOK || errb.Len() != 0 {
				t.Fatalf("status: %d / stderr %q; want exit 0 and no diagnostic", code, errb.String())
			}
			// status never repairs, creates or re-permissions the file.
			after, afterErr := os.Lstat(path)
			if (beforeErr == nil) != (afterErr == nil) || (beforeErr == nil && (before.Mode() != after.Mode() || before.Size() != after.Size())) {
				t.Fatalf("agent.json changed: %v %v -> %v %v", before, beforeErr, after, afterErr)
			}
		})
	}
}
