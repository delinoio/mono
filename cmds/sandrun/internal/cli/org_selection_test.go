// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/internal/credstore"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// savedOrganization returns the organization ID in config.json, or "" when
// the file or the field is missing.
func savedOrganization(t *testing.T, f *fixture) string {
	t.Helper()
	s, err := (&app{env: Env{LookupEnv: func(k string) (string, bool) { v, ok := f.env[k]; return v, ok }}}).loadSettings()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	return s.OrganizationID
}

// seedSavedOrganization writes config.json directly, so that a test can save
// an ID spelling that the fake server would not accept for 'org use'.
func seedSavedOrganization(t *testing.T, f *fixture, org string) {
	t.Helper()
	b := []byte(`{"organization_id":"` + org + `"}`)
	if err := os.WriteFile(filepath.Join(f.cfg, configFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// becomeMember makes the stored Logto access token belong to a plain member of
// org, so that 'member leave' can remove the caller. The seeded owner cannot
// leave.
func becomeMember(t *testing.T, f *fixture, org string) {
	t.Helper()
	const memberID = "member-2"
	if !f.srv.AddMember(org, memberID, sandrunv1.Role_ROLE_MEMBER) {
		t.Fatalf("AddMember: unknown organization %s", org)
	}
	jwt := "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"`+memberID+`"}`)) + ".sig"
	f.srv.AccessToken = jwt
	st := credstore.Store{Dir: f.cfg, Program: "sandrun"}
	if err := st.Save(&credstore.Credentials{
		LogtoEndpoint: "https://logto.example.com", AppID: "app", Resource: DefaultLogtoResource,
		RefreshToken: "refresh", AccessToken: jwt, AccessTokenExpiry: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
}

// requireNoSelection checks that an organization-scoped command without an
// override no longer selects any organization.
func requireNoSelection(t *testing.T, f *fixture) {
	t.Helper()
	delete(f.env, EnvOrganization)
	r := f.run("", "member", "list")
	if r.code != ExitUsage || !strings.Contains(r.stderr, "needs an organization") {
		t.Fatalf("member list after cleanup = %d, stdout %q, stderr %q; want the missing organization usage error", r.code, r.stdout, r.stderr)
	}
}

// 'org delete' of the saved organization clears the saved selection, however
// the UUID letter case differs, and a later command without an override does
// not select the removed ID.
func TestOrgDeleteClearsSavedOrganization(t *testing.T) {
	for name, spell := range map[string]func(string) string{
		"same spelling":  func(s string) string { return s },
		"saved in upper": strings.ToUpper,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seedSavedOrganization(t, f, spell(f.org))
			r := f.ok("", "org", "delete", f.org)
			if !strings.Contains(r.stderr, "Deleted the organization") {
				t.Fatalf("stderr = %q", r.stderr)
			}
			if got := savedOrganization(t, f); got != "" {
				t.Fatalf("saved organization = %q, want it cleared", got)
			}
			requireNoSelection(t, f)
		})
	}
}

// 'member leave' of the saved organization clears the saved selection. An
// explicit --org that equals the saved ID, in any letter case, clears it too.
func TestMemberLeaveClearsSavedOrganization(t *testing.T) {
	for name, tc := range map[string]struct {
		saved func(string) string
		args  func(org string) []string
	}{
		"saved organization": {func(s string) string { return s }, func(string) []string { return []string{"member", "leave"} }},
		"matching --org":     {func(s string) string { return s }, func(org string) []string { return []string{"--org", org, "member", "leave"} }},
		"saved in upper":     {strings.ToUpper, func(org string) []string { return []string{"--org", org, "member", "leave"} }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			becomeMember(t, f, f.org)
			seedSavedOrganization(t, f, tc.saved(f.org))
			f.ok("", tc.args(f.org)...)
			if got := savedOrganization(t, f); got != "" {
				t.Fatalf("saved organization = %q, want it cleared", got)
			}
			requireNoSelection(t, f)
		})
	}
	t.Run("matching SANDRUN_ORG", func(t *testing.T) {
		f := newFixture(t)
		becomeMember(t, f, f.org)
		f.ok("", "org", "use", f.org)
		f.env[EnvOrganization] = f.org
		f.ok("", "member", "leave")
		if got := savedOrganization(t, f); got != "" {
			t.Fatalf("saved organization = %q, want it cleared", got)
		}
		requireNoSelection(t, f)
	})
}

// A successful operation on a different organization, with or without an
// explicit override, leaves the saved default in place.
func TestLeaveAndDeleteKeepDifferentSavedOrganization(t *testing.T) {
	t.Run("org delete", func(t *testing.T) {
		f := newFixture(t)
		other := f.srv.AddOrganization("other").GetOrganizationId()
		f.ok("", "org", "use", f.org)
		f.ok("", "org", "delete", other)
		if got := savedOrganization(t, f); got != f.org {
			t.Fatalf("saved organization = %q, want %q", got, f.org)
		}
	})
	t.Run("member leave with --org", func(t *testing.T) {
		f := newFixture(t)
		other := f.srv.AddOrganization("other").GetOrganizationId()
		becomeMember(t, f, other)
		f.ok("", "org", "use", f.org)
		f.ok("", "--org", other, "member", "leave")
		if got := savedOrganization(t, f); got != f.org {
			t.Fatalf("saved organization = %q, want %q", got, f.org)
		}
	})
	t.Run("member leave with SANDRUN_ORG", func(t *testing.T) {
		f := newFixture(t)
		other := f.srv.AddOrganization("other").GetOrganizationId()
		becomeMember(t, f, other)
		f.ok("", "org", "use", f.org)
		f.env[EnvOrganization] = other
		f.ok("", "member", "leave")
		if got := savedOrganization(t, f); got != f.org {
			t.Fatalf("saved organization = %q, want %q", got, f.org)
		}
	})
}

// A failed RPC preserves the saved selection.
func TestFailedLeaveAndDeleteKeepSavedOrganization(t *testing.T) {
	t.Run("org delete", func(t *testing.T) {
		f := newFixture(t)
		f.ok("", "org", "use", f.org)
		f.srv.Fail(sandrunv1connect.OrganizationServiceDeleteOrganizationProcedure,
			connect.NewError(connect.CodePermissionDenied, errors.New("denied")))
		if r := f.run("", "org", "delete", f.org); r.code != ExitError {
			t.Fatalf("org delete = %d, want %d: %s", r.code, ExitError, r.stderr)
		}
		if got := savedOrganization(t, f); got != f.org {
			t.Fatalf("saved organization = %q, want %q", got, f.org)
		}
	})
	t.Run("member leave", func(t *testing.T) {
		f := newFixture(t)
		becomeMember(t, f, f.org)
		f.ok("", "org", "use", f.org)
		f.srv.Fail(sandrunv1connect.MemberServiceRemoveMemberProcedure,
			connect.NewError(connect.CodeFailedPrecondition, errors.New("last owner")))
		if r := f.run("", "member", "leave"); r.code != ExitError {
			t.Fatalf("member leave = %d, want %d: %s", r.code, ExitError, r.stderr)
		}
		if got := savedOrganization(t, f); got != f.org {
			t.Fatalf("saved organization = %q, want %q", got, f.org)
		}
	})
}

// With no saved organization, a successful delete leaves no settings file
// behind and still succeeds.
func TestOrgDeleteWithoutSavedOrganizationWritesNothing(t *testing.T) {
	f := newFixture(t)
	f.ok("", "org", "delete", f.org)
	if _, err := os.Stat(filepath.Join(f.cfg, configFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config.json stat error = %v, want not exist", err)
	}
}

// The cleanup and 'org use' take the same cross-process lock for their
// read-modify-write. While another process holds the lock, neither command
// touches config.json, so a cleanup cannot clear a newer selection that it
// did not read under the lock. Both serialized orders keep the new selection.
func TestSavedOrganizationUpdatesWaitForSettingsLock(t *testing.T) {
	// setup saves the organization that the test deletes and creates the one
	// that it selects instead.
	setup := func(t *testing.T) (f *fixture, other string) {
		f = newFixture(t)
		other = f.srv.AddOrganization("other").GetOrganizationId()
		f.ok("", "org", "use", f.org)
		return f, other
	}
	requireBoth := func(t *testing.T, f *fixture, other string, commands ...<-chan result) {
		t.Helper()
		for _, done := range commands {
			if r := <-done; r.code != ExitOK {
				t.Fatalf("command exited %d: %s", r.code, r.stderr)
			}
		}
		if got := savedOrganization(t, f); got != other {
			t.Fatalf("saved organization = %q, want %q", got, other)
		}
	}

	t.Run("contended", func(t *testing.T) {
		f, other := setup(t)
		// Hold the successful responses of both commands, so that both have
		// passed the credential load, which takes the store lock on Windows,
		// before the lock below is taken. Both holds are in place before
		// either command starts, so each command uses the same transport.
		heldUse, releaseUse := holdResponse(t, f, sandrunv1connect.OrganizationServiceGetOrganizationProcedure)
		heldDelete, releaseDelete := holdResponse(t, f, sandrunv1connect.OrganizationServiceDeleteOrganizationProcedure)
		used := start(f, "org", "use", other)
		deleted := start(f, "org", "delete", f.org)
		awaitBothHeld(t, heldUse, heldDelete, used, deleted)

		// Only the settings updates after the responses can now wait for the
		// lock.
		lock := holdSettingsLock(t, credstore.Store{Dir: f.cfg, Program: "sandrun"})
		releaseUse()
		releaseDelete()

		select {
		case r := <-deleted:
			t.Fatalf("org delete finished while the settings lock was held: %+v", r)
		case r := <-used:
			t.Fatalf("org use finished while the settings lock was held: %+v", r)
		case <-time.After(300 * time.Millisecond):
		}
		if got := savedOrganization(t, f); got != f.org {
			t.Fatalf("saved organization changed to %q while the lock was held", got)
		}

		if err := lock.stop(lockSetupTimeout); err != nil {
			t.Fatal(err)
		}
		requireBoth(t, f, other, deleted, used)
	})

	// The delete response arrives after 'org use' saved, so the cleanup runs
	// last and must keep the new selection.
	t.Run("cleanup after use", func(t *testing.T) {
		f, other := setup(t)
		held, release := holdResponse(t, f, sandrunv1connect.OrganizationServiceDeleteOrganizationProcedure)
		deleted := start(f, "org", "delete", f.org)
		awaitHeld(t, held, deleted)
		f.ok("", "org", "use", other)
		release()
		requireBoth(t, f, other, deleted)
	})

	// The lookup response arrives after the cleanup, so 'org use' saves last.
	t.Run("cleanup before use", func(t *testing.T) {
		f, other := setup(t)
		held, release := holdResponse(t, f, sandrunv1connect.OrganizationServiceGetOrganizationProcedure)
		used := start(f, "org", "use", other)
		awaitHeld(t, held, used)
		f.ok("", "org", "delete", f.org)
		release()
		requireBoth(t, f, other, used)
	})
}

// A cleanup that cannot take the settings lock warns but does not fail the
// command, because the server already applied the operation.
func TestOrgDeleteCleanupFailureWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Not run on Windows: the credential load there also takes the lock,
		// so the fixture could not reach the cleanup with a broken lock path.
		t.Skip("the credential load takes the store lock on Windows")
	}
	f := newFixture(t)
	f.ok("", "org", "use", f.org)
	// A directory in place of the lock file makes the lock fail to open while
	// the credential load, which does not lock on Linux and macOS, still works.
	lock := filepath.Join(f.cfg, credstore.LockFileName)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	r := f.run("", "org", "delete", f.org)
	if r.code != 0 {
		t.Fatalf("org delete = %d, want 0: %s", r.code, r.stderr)
	}
	if !strings.Contains(r.stderr, "Deleted the organization") || !strings.Contains(r.stderr, "warning: could not clear the saved organization "+f.org) {
		t.Fatalf("stderr = %q, want the delete message and the cleanup warning", r.stderr)
	}
	if got := savedOrganization(t, f); got != f.org {
		t.Fatalf("saved organization = %q, want %q kept after the failed cleanup", got, f.org)
	}
}

// The cleanup warning uses the standard warning format: one escaped line whose
// prefix follows the color mode, even when the settings path holds control
// characters.
func TestOrgDeleteCleanupWarningIsEscapedLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the credential load takes the store lock on Windows")
	}
	for _, color := range []bool{false, true} {
		name := "no color"
		if color {
			name = "color"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.ok("", "org", "use", f.org)
			// A directory name with a line feed and an escape sequence is valid on Linux.
			cfg := filepath.Join(t.TempDir(), "a\nb\x1b[31mc")
			if err := os.Rename(f.cfg, cfg); err != nil {
				t.Fatal(err)
			}
			f.cfg = cfg
			f.env[EnvConfigDir] = cfg
			if color {
				delete(f.env, EnvNoColor)
			}
			lock := filepath.Join(cfg, credstore.LockFileName)
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(lock, 0o700); err != nil {
				t.Fatal(err)
			}
			r := f.run("", "org", "delete", f.org)
			if r.code != 0 {
				t.Fatalf("org delete = %d, want 0: %s", r.code, r.stderr)
			}
			var warnings []string
			for _, line := range strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n") {
				if strings.Contains(line, "could not clear the saved organization") {
					warnings = append(warnings, line)
				}
			}
			if len(warnings) != 1 {
				t.Fatalf("got %d warning lines in %q, want 1", len(warnings), r.stderr)
			}
			w := warnings[0]
			if !strings.Contains(w, `a\nb\x1b[31mc`) {
				t.Fatalf("warning %q does not hold the escaped path", w)
			}
			if got := strings.Count(r.stderr, "\x1b"); got != map[bool]int{false: 0, true: 2}[color] {
				t.Fatalf("stderr %q holds %d raw ESC bytes", r.stderr, got)
			}
			if color != strings.HasPrefix(w, "\x1b[33mwarning:\x1b[0m ") {
				t.Fatalf("warning %q does not follow color mode %v", w, color)
			}
		})
	}
}

// A cleanup that cannot read or parse the settings file warns, succeeds and
// leaves the file as it is, because the file can still hold the removed ID. A
// later 'org use' replaces a malformed file.
func TestCleanupSettingsReadFailureWarns(t *testing.T) {
	const malformed = `{"organization_id":`
	// Each case breaks config.json and returns a check that it was left alone.
	failures := map[string]func(t *testing.T, path string) func(){
		"malformed JSON": func(t *testing.T, path string) func() {
			if err := os.WriteFile(path, []byte(malformed), 0o600); err != nil {
				t.Fatal(err)
			}
			return func() {
				if b, err := os.ReadFile(path); err != nil || string(b) != malformed {
					t.Fatalf("config.json = %q, %v; want it unchanged", b, err)
				}
			}
		},
		// A directory in place of the file fails the read for every user,
		// including root, on every platform.
		"read failure": func(t *testing.T, path string) func() {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			return func() {
				if info, err := os.Stat(path); err != nil || !info.IsDir() {
					t.Fatalf("config.json stat = %v, %v; want the directory unchanged", info, err)
				}
			}
		},
	}
	for name, breakSettings := range failures {
		for command, args := range map[string]func(org string) []string{
			"org delete":   func(org string) []string { return []string{"org", "delete", org} },
			"member leave": func(org string) []string { return []string{"--org", org, "member", "leave"} },
		} {
			t.Run(command+"/"+name, func(t *testing.T) {
				f := newFixture(t)
				if command == "member leave" {
					becomeMember(t, f, f.org)
				}
				intact := breakSettings(t, filepath.Join(f.cfg, configFile))
				r := f.run("", args(f.org)...)
				if r.code != ExitOK {
					t.Fatalf("%s = %d, want 0: %s", command, r.code, r.stderr)
				}
				if !strings.Contains(r.stderr, "warning: could not clear the saved organization "+f.org) {
					t.Fatalf("stderr = %q, want the cleanup warning", r.stderr)
				}
				intact()
			})
		}
	}
	t.Run("org use replaces a malformed file", func(t *testing.T) {
		f := newFixture(t)
		if err := os.WriteFile(filepath.Join(f.cfg, configFile), []byte(malformed), 0o600); err != nil {
			t.Fatal(err)
		}
		f.ok("", "org", "use", f.org)
		if got := savedOrganization(t, f); got != f.org {
			t.Fatalf("saved organization = %q, want %q", got, f.org)
		}
	})
}

// A missing settings file or a selection of another organization needs no
// cleanup warning.
func TestCleanupWithoutMatchingSelectionDoesNotWarn(t *testing.T) {
	for name, saved := range map[string]string{
		"missing file":       "",
		"other organization": "00000000-0000-0000-0000-000000000000",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if saved != "" {
				seedSavedOrganization(t, f, saved)
			}
			r := f.ok("", "org", "delete", f.org)
			if strings.Contains(r.stderr, "warning:") {
				t.Fatalf("stderr = %q, want no warning", r.stderr)
			}
			if got := savedOrganization(t, f); got != saved {
				t.Fatalf("saved organization = %q, want %q", got, saved)
			}
		})
	}
}

// holdResponse delays the next response of procedure after the fake server has
// handled the request. held closes when the response is ready, and release
// delivers it. Commands started before the call keep their transport.
func holdResponse(t *testing.T, f *fixture, procedure string) (held <-chan struct{}, release func()) {
	t.Helper()
	next := http.DefaultTransport
	if f.httpClient != nil {
		next = f.httpClient.Transport
	}
	ready := make(chan struct{})
	released := make(chan struct{})
	release = sync.OnceFunc(func() { close(released) })
	t.Cleanup(release)
	var taken atomic.Bool
	f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		res, err := next.RoundTrip(r)
		if r.URL.Path == procedure && taken.CompareAndSwap(false, true) {
			close(ready)
			select {
			case <-released:
			case <-r.Context().Done():
			}
		}
		return res, err
	})}
	return ready, release
}

// lockSetupTimeout bounds the wait of a test for a lock holder to acquire or
// release a lock.
const lockSetupTimeout = 10 * time.Second

// lockHolder runs a lock function in the background. Its callback reports that
// the lock is held and keeps it until stop or release.
type lockHolder struct {
	locked   chan struct{}
	unlock   chan struct{}
	finished chan struct{}
	release  func()
	err      error // the result of the lock function; valid after finished closes
}

// startLockHolder calls withLock in a goroutine, in the shape of
// credstore.Store.WithLock.
func startLockHolder(withLock func(func() error) error) *lockHolder {
	h := &lockHolder{
		locked:   make(chan struct{}),
		unlock:   make(chan struct{}),
		finished: make(chan struct{}),
	}
	h.release = sync.OnceFunc(func() { close(h.unlock) })
	go func() {
		defer close(h.finished)
		h.err = withLock(func() error {
			close(h.locked)
			<-h.unlock
			return nil
		})
	}()
	return h
}

// awaitLocked waits until the callback holds the lock. A lock function that
// finishes first, as it does when it cannot acquire the lock, returns its own
// error here instead of leaving the wait to the timeout.
func (h *lockHolder) awaitLocked(timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-h.locked:
		return nil
	case <-h.finished:
		if h.err == nil {
			return errors.New("the lock function returned before its callback ran")
		}
		return h.err
	case <-timer.C:
		return errors.New("the lock was not acquired in time")
	}
}

// stop releases the lock, which is safe to repeat, and returns the result of
// the lock function. It returns an error when the lock function does not
// finish within timeout.
func (h *lockHolder) stop(timeout time.Duration) error {
	h.release()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-h.finished:
		return h.err
	case <-timer.C:
		return errors.New("the lock was not released in time")
	}
}

// holdSettingsLock takes the store lock and keeps it until the returned holder is
// stopped or the test ends. The release is registered before the wait for the
// lock, so a failure at any later point still releases an acquired lock.
func holdSettingsLock(t *testing.T, st credstore.Store) *lockHolder {
	t.Helper()
	h := startLockHolder(st.WithLock)
	t.Cleanup(func() {
		if err := h.stop(lockSetupTimeout); err != nil {
			t.Errorf("release the store lock: %v", err)
		}
	})
	if err := h.awaitLocked(lockSetupTimeout); err != nil {
		t.Fatalf("take the store lock: %v", err)
	}
	return h
}

// A lock function that fails before its callback is reported at once with its
// own error, and not after the setup timeout. A lock function that never
// calls back is reported at the timeout.
func TestLockHolderReportsAcquisitionFailure(t *testing.T) {
	t.Run("lock error", func(t *testing.T) {
		want := errors.New("open lock file: input/output error")
		h := startLockHolder(func(func() error) error { return want })
		begin := time.Now()
		if err := h.awaitLocked(time.Minute); !errors.Is(err, want) {
			t.Fatalf("awaitLocked = %v, want %v", err, want)
		}
		if elapsed := time.Since(begin); elapsed > 30*time.Second {
			t.Fatalf("awaitLocked took %v, want a prompt report", elapsed)
		}
		if err := h.stop(time.Minute); !errors.Is(err, want) {
			t.Fatalf("stop = %v, want %v", err, want)
		}
	})
	t.Run("no callback", func(t *testing.T) {
		stuck := make(chan struct{})
		t.Cleanup(func() { close(stuck) })
		h := startLockHolder(func(func() error) error { <-stuck; return nil })
		if err := h.awaitLocked(50 * time.Millisecond); err == nil {
			t.Fatal("awaitLocked succeeded without a callback")
		}
	})
	t.Run("acquired", func(t *testing.T) {
		h := startLockHolder(func(fn func() error) error { return fn() })
		if err := h.awaitLocked(time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := h.stop(time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := h.stop(time.Minute); err != nil {
			t.Fatalf("second stop = %v, want the same result", err)
		}
	})
}

// start runs a command in the background.
func start(f *fixture, args ...string) <-chan result {
	done := make(chan result, 1)
	go func() { done <- f.run("", args...) }()
	return done
}

// awaitHeld waits until the response of a started command is held.
func awaitHeld(t *testing.T, held <-chan struct{}, done <-chan result) {
	t.Helper()
	select {
	case <-held:
	case r := <-done:
		t.Fatalf("command finished before its response was held: %+v", r)
	case <-time.After(10 * time.Second):
		t.Fatal("no response was held")
	}
}

// awaitBothHeld waits until the responses of two started commands are held. It
// reports a command that finishes first, and bounds the wait.
func awaitBothHeld(t *testing.T, heldA, heldB <-chan struct{}, doneA, doneB <-chan result) {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for heldA != nil || heldB != nil {
		select {
		case <-heldA:
			heldA = nil
		case <-heldB:
			heldB = nil
		case r := <-doneA:
			t.Fatalf("command finished before its response was held: %+v", r)
		case r := <-doneB:
			t.Fatalf("command finished before its response was held: %+v", r)
		case <-timer.C:
			t.Fatal("not every response was held")
		}
	}
}

// departures of one organization, by the command that causes them.
var departureCommands = map[string]func(org string) []string{
	"org delete":   func(org string) []string { return []string{"org", "delete", org} },
	"member leave": func(org string) []string { return []string{"--org", org, "member", "leave"} },
}

// A lookup that is older than a completed delete or leave of the same
// organization cannot save it again. The departure finishes while the lookup
// response is held, so 'org use' holds no lock during the RPC.
func TestOrgUseDoesNotRestoreDepartedOrganization(t *testing.T) {
	for command, args := range departureCommands {
		t.Run(command, func(t *testing.T) {
			f := newFixture(t)
			if command == "member leave" {
				becomeMember(t, f, f.org)
			}
			f.ok("", "org", "use", f.org)
			held, release := holdResponse(t, f, sandrunv1connect.OrganizationServiceGetOrganizationProcedure)
			used := start(f, "org", "use", f.org)
			awaitHeld(t, held, used)
			f.ok("", args(f.org)...)
			release()
			r := <-used
			if r.code != ExitError || !strings.Contains(r.stderr, "was deleted or left") || strings.Contains(r.stderr, "Saved the organization") {
				t.Fatalf("org use = %d, stderr %q; want the departure error", r.code, r.stderr)
			}
			if got := savedOrganization(t, f); got != "" {
				t.Fatalf("saved organization = %q, want it to stay cleared", got)
			}
			requireNoSelection(t, f)
		})
		// The record is written although the settings cleanup fails on a
		// malformed file.
		t.Run(command+" with malformed settings", func(t *testing.T) {
			f := newFixture(t)
			if command == "member leave" {
				becomeMember(t, f, f.org)
			}
			held, release := holdResponse(t, f, sandrunv1connect.OrganizationServiceGetOrganizationProcedure)
			used := start(f, "org", "use", f.org)
			awaitHeld(t, held, used)
			path := filepath.Join(f.cfg, configFile)
			if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			f.ok("", args(f.org)...)
			release()
			if r := <-used; r.code != ExitError {
				t.Fatalf("org use = %d, want %d: %s", r.code, ExitError, r.stderr)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != "{" {
				t.Fatalf("config.json = %q, %v; want it unchanged", b, err)
			}
		})
	}
}

// A departure from one organization does not stop a concurrent selection of
// another one.
func TestOrgUseKeepsSelectionOfOtherOrganization(t *testing.T) {
	for command, args := range departureCommands {
		t.Run(command, func(t *testing.T) {
			f := newFixture(t)
			other := f.srv.AddOrganization("other").GetOrganizationId()
			if command == "member leave" {
				becomeMember(t, f, f.org)
			}
			f.ok("", "org", "use", f.org)
			held, release := holdResponse(t, f, sandrunv1connect.OrganizationServiceGetOrganizationProcedure)
			used := start(f, "org", "use", other)
			awaitHeld(t, held, used)
			f.ok("", args(f.org)...)
			release()
			if r := <-used; r.code != ExitOK {
				t.Fatalf("org use = %d, want 0: %s", r.code, r.stderr)
			}
			if got := savedOrganization(t, f); got != other {
				t.Fatalf("saved organization = %q, want %q", got, other)
			}
		})
	}
}

// An earlier departure does not block a new lookup of the same organization,
// for example after the user joins it again.
func TestOrgUseAfterRejoin(t *testing.T) {
	f := newFixture(t)
	becomeMember(t, f, f.org)
	f.ok("", "--org", f.org, "member", "leave")
	if !f.srv.AddMember(f.org, "member-2", sandrunv1.Role_ROLE_MEMBER) {
		t.Fatal("AddMember: unknown organization")
	}
	f.ok("", "org", "use", f.org)
	if got := savedOrganization(t, f); got != f.org {
		t.Fatalf("saved organization = %q, want %q", got, f.org)
	}
}

// Departure records that are not valid JSON do not block 'org use', and the
// next departure replaces them and stays visible to an older lookup.
func TestOrgUseWithMalformedDepartureRecords(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.cfg, departureFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.ok("", "org", "use", f.org)
	held, release := holdResponse(t, f, sandrunv1connect.OrganizationServiceGetOrganizationProcedure)
	used := start(f, "org", "use", f.org)
	awaitHeld(t, held, used)
	f.ok("", "org", "delete", f.org)
	release()
	if r := <-used; r.code != ExitError {
		t.Fatalf("org use = %d, want %d: %s", r.code, ExitError, r.stderr)
	}
}

// A departure that cannot be recorded warns, and the saved selection is
// cleared nevertheless.
func TestDepartureRecordFailureWarns(t *testing.T) {
	f := newFixture(t)
	f.ok("", "org", "use", f.org)
	if err := os.Mkdir(filepath.Join(f.cfg, departureFile), 0o700); err != nil {
		t.Fatal(err)
	}
	r := f.ok("", "org", "delete", f.org)
	if !strings.Contains(r.stderr, "warning: could not clear the saved organization "+f.org) {
		t.Fatalf("stderr = %q, want the cleanup warning", r.stderr)
	}
	if got := savedOrganization(t, f); got != "" {
		t.Fatalf("saved organization = %q, want it cleared", got)
	}
}
