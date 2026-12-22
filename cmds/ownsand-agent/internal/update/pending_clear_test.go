// SPDX-License-Identifier: FSL-1.1-ALv2

package update

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// storeBreakingInstaller fails the installation and, in the same call, makes
// the agent state file unwritable and unreadable, so the updater's clear of
// the PendingUpdate record after the installer error fails too. It replaces
// agent.json with a directory, which every platform refuses to read or to
// rename a file onto. restore puts the saved bytes back.
type storeBreakingInstaller struct {
	t       *testing.T
	st      *store.Store
	saved   []byte
	broken  atomic.Bool
	failErr error
}

func (i *storeBreakingInstaller) Install(string) error {
	path := i.st.Path(store.AgentFile)
	data, err := os.ReadFile(path)
	if err != nil {
		i.t.Errorf("read agent state before breaking it: %v", err)
	}
	i.saved = data
	if err := os.Remove(path); err != nil {
		i.t.Errorf("remove agent state: %v", err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		i.t.Errorf("replace agent state with a directory: %v", err)
	}
	i.broken.Store(true)
	return i.failErr
}

func (i *storeBreakingInstaller) restore() {
	i.t.Helper()
	path := i.st.Path(store.AgentFile)
	if err := os.Remove(path); err != nil {
		i.t.Fatalf("remove the directory at the agent state path: %v", err)
	}
	if err := os.WriteFile(path, i.saved, 0o600); err != nil {
		i.t.Fatalf("restore agent state: %v", err)
	}
	i.broken.Store(false)
}

// TestFailedPendingClearIsReconciledBeforeSettle covers an installer error
// whose PendingUpdate clear also fails. A later same-version pin or withdrawal
// must not report success while the record remains, and after it succeeds a
// restart at the unchanged running version must report no failed update.
func TestFailedPendingClearIsReconciledBeforeSettle(t *testing.T) {
	for _, tc := range []struct {
		name   string
		settle func(u *Updater) error
	}{
		{"same-version pin", func(u *Updater) error {
			return u.Handle(context.Background(), &ownsandv1.UpdateAgentCommand{TargetVersion: "1.0.0"})
		}},
		{"withdrawal", func(u *Updater) error { return u.Withdraw() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRelease(t, nil)
			busy := &atomic.Bool{}
			u, _, _ := newUpdater(t, r, "1.0.0", busy)
			busy.Store(true)
			if err := update(u, "1.1.0", false); err != nil {
				t.Fatalf("queue update: %v", err)
			}
			breaker := &storeBreakingInstaller{t: t, st: u.opts.Store, failErr: errors.New("injected installer failure")}
			u.opts.Installer = breaker
			busy.Store(false)
			if installed, err := u.TryInstall(); installed || err == nil {
				t.Fatalf("TryInstall = %v, %v; want an installer error", installed, err)
			}
			if !breaker.broken.Load() {
				t.Fatal("the installer did not run")
			}
			if state, target := u.State(); state != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_FAILED || target != "1.1.0" {
				t.Fatalf("after the install failure: state %v, target %q; want FAILED, 1.1.0", state, target)
			}

			// Storage is still broken: the settle must fail and keep the state.
			if err := tc.settle(u); err == nil {
				t.Fatal("settle succeeded while the pending record remained")
			}
			if state, target := u.State(); state != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_FAILED || target != "1.1.0" {
				t.Fatalf("after the refused settle: state %v, target %q; want FAILED, 1.1.0", state, target)
			}

			breaker.restore()
			if err := tc.settle(u); err != nil {
				t.Fatalf("settle after storage recovered: %v", err)
			}
			if state, target := u.State(); state != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE || target != "" {
				t.Fatalf("after the settle: state %v, target %q; want UP_TO_DATE with no target", state, target)
			}
			agent, err := u.opts.Store.LoadAgent()
			if err != nil {
				t.Fatal(err)
			}
			if agent.PendingUpdate != nil {
				t.Fatalf("pending update record remains after the settle: %+v", *agent.PendingUpdate)
			}

			// Restart at the unchanged running version.
			opts := u.opts
			restarted, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			if state, target := restarted.State(); state != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE || target != "" {
				t.Fatalf("after restart: state %v, target %q; want UP_TO_DATE with no target", state, target)
			}
			agent, err = opts.Store.LoadAgent()
			if err != nil {
				t.Fatal(err)
			}
			if agent.PendingUpdate != nil {
				t.Fatalf("pending update record remains after restart: %+v", *agent.PendingUpdate)
			}
		})
	}
}

// TestRejectedPinKeepsQueuedUpdate covers a same-version pin that cannot clear
// an owed PendingUpdate record while a later update is queued. The rejected pin
// must leave the queued artifact, status and command order usable.
func TestRejectedPinKeepsQueuedUpdate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		recover bool
	}{
		{"queued update installs after the refused pin", false},
		{"successful pin removes the queue", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRelease(t, nil)
			busy := &atomic.Bool{}
			u, inst, _ := newUpdater(t, r, "1.0.0", busy)
			busy.Store(true)
			if err := update(u, "1.1.0", false); err != nil {
				t.Fatalf("queue update: %v", err)
			}
			breaker := &storeBreakingInstaller{t: t, st: u.opts.Store, failErr: errors.New("injected installer failure")}
			u.opts.Installer = breaker
			busy.Store(false)
			if installed, err := u.TryInstall(); installed || err == nil {
				t.Fatalf("TryInstall = %v, %v; want an installer error", installed, err)
			}

			// A later update queues while the device is busy, then storage
			// breaks again before the pin arrives.
			breaker.restore()
			u.opts.Installer = inst
			busy.Store(true)
			if err := update(u, "1.1.0", false); err != nil {
				t.Fatalf("queue later update: %v", err)
			}
			artifact, applied := u.artifact, u.applied
			_ = breaker.Install("")

			if err := update(u, "1.0.0", false); err == nil {
				t.Fatal("pin succeeded while the pending record remained")
			}
			if state, target := u.State(); state != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE || target != "1.1.0" {
				t.Fatalf("after the refused pin: state %v, target %q; want PENDING_IDLE, 1.1.0", state, target)
			}
			if u.artifact != artifact || u.applied != applied {
				t.Fatalf("after the refused pin: artifact %q, order %d; want %q, %d", u.artifact, u.applied, artifact, applied)
			}
			if _, err := os.Stat(artifact); err != nil {
				t.Fatalf("queued artifact: %v", err)
			}
			breaker.restore()

			if tc.recover {
				if err := update(u, "1.0.0", false); err != nil {
					t.Fatalf("pin after storage recovered: %v", err)
				}
				if state, target := u.State(); state != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE || target != "" {
					t.Fatalf("after the pin: state %v, target %q; want UP_TO_DATE with no target", state, target)
				}
				agent, err := u.opts.Store.LoadAgent()
				if err != nil {
					t.Fatal(err)
				}
				if agent.PendingUpdate != nil {
					t.Fatalf("pending update record remains after the pin: %+v", *agent.PendingUpdate)
				}
				if _, err := os.Stat(artifact); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("queued artifact after the pin: %v; want removed", err)
				}
			}
			busy.Store(false)
			installed, err := u.TryInstall()
			if err != nil || installed == tc.recover {
				t.Fatalf("TryInstall = %v, %v; want installed %v", installed, err, !tc.recover)
			}
		})
	}
}
