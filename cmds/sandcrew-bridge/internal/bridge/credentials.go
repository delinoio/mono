// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/credwatch"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// watchCredential runs watcher, which was created with err before the
// agent started.
func (b *Bridge) watchCredential(ctx context.Context, watcher *credwatch.Watcher, err error) {
	watchFailed := func(err error) {
		b.logger.Warn("credential watch failed", "error_kind", "CREDENTIAL_WATCH_FAILED", "error", err)
		b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_WATCH_FAILED, "the credential file cannot be watched")
	}
	if err != nil {
		watchFailed(err)
		return
	}
	watchCtx, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	b.credMu.Lock()
	b.credWatch, b.credStop, b.credStopped = watcher, stop, stopped
	b.credMu.Unlock()
	go func() {
		defer close(stopped)
		b.cfg.RunCredentialWatcher(watchCtx, watcher, credwatch.Handlers{
			Change: b.emitCredentialUpdate,
			Error:  watchFailed,
			PollingOnly: func(err error) {
				b.logger.Warn("credential file notifications are not available; polling only", "error", err, "check_interval", b.cfg.CredentialInterval.String())
			},
		})
	}()
}

// emitCredentialUpdate writes a credential_update with revision to stdout
// only. The event carries no credential content.
func (b *Bridge) emitCredentialUpdate(revision uint64) {
	b.logger.Info("credential file changed", "revision", revision)
	if err := b.log.WriteStdoutOnly(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_CredentialUpdate{CredentialUpdate: &sandcrewv1.CredentialUpdate{
		Kind:     sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON,
		Revision: revision,
	}}}); err != nil {
		b.logger.Warn("credential update write failed", "error", err)
	}
}

// flushCredential stops the credential watcher and checks the file once more,
// so a completed change that the watcher still held in its quiet period (or
// had not seen yet) reaches stdout before agent_exited seals the log. It
// publishes at most one credential_update, with the next revision, and none
// when the content is unchanged, already announced or, after an interrupted
// write of the ended agent, not a complete JSON object. The whole step is
// bounded by credentialFlushTimeout; on a timeout it skips the update, because
// a watcher that did not stop could publish a later revision out of order.
func (b *Bridge) flushCredential() {
	b.credMu.Lock()
	watcher, stop, stopped := b.credWatch, b.credStop, b.credStopped
	b.credWatch, b.credStop, b.credStopped = nil, nil, nil
	b.credMu.Unlock()
	if watcher == nil {
		return
	}
	stop()
	timeout := time.NewTimer(credentialFlushTimeout)
	defer timeout.Stop()
	select {
	case <-stopped:
	case <-timeout.C:
		b.logger.Warn("the credential watcher did not stop in time; skipping the final credential check")
		return
	}
	type checkResult struct {
		changed  bool
		revision uint64
		err      error
	}
	result := make(chan checkResult, 1)
	go func() {
		changed, revision, err := watcher.CheckFinal()
		result <- checkResult{changed, revision, err}
	}()
	select {
	case r := <-result:
		if errors.Is(r.err, credwatch.ErrIncomplete) {
			b.logger.Warn("the credential file is incomplete; skipping the final credential update", "error_kind", "CREDENTIAL_INCOMPLETE")
			return
		}
		if r.err != nil {
			// The watcher reported the first failure with CREDENTIAL_WATCH_FAILED.
			b.logger.Warn("the final credential check failed", "error", r.err)
			return
		}
		if r.changed {
			b.emitCredentialUpdate(r.revision)
		}
	case <-timeout.C:
		b.logger.Warn("the final credential check did not finish in time")
	}
}
