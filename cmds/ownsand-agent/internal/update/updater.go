// SPDX-License-Identifier: FSL-1.1-ALv2

package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/releasemanifest"
	"github.com/delinoio/mono/internal/semver"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const maxManifestBytes = releasemanifest.MaxManifestBytes

// MaxArtifactBytes is the inclusive size limit for an update executable.
const MaxArtifactBytes = 512 << 20

// MaxSignatureBytes is the inclusive size limit for the downloaded manifest
// signature file. The release-manifest tool applies the same limit.
const MaxSignatureBytes = releasemanifest.MaxSignatureBytes

const artifactRetryDelay = time.Second

// Per-request time limits. Each limit covers the whole request: connecting,
// response headers and reading the body. A stalled server therefore cannot
// hold an update command open until the channel context ends.
const (
	// manifestRequestTimeout bounds one manifest or signature request.
	manifestRequestTimeout = 30 * time.Second
	// artifactRequestTimeout bounds one artifact request. It is sized for
	// MaxArtifactBytes on a slow link (512 MiB in 30 minutes is about 2.4 Mbit/s).
	artifactRequestTimeout = 30 * time.Minute
)

// manifestTimeout and artifactTimeout are variables only so that tests can
// shorten them. Production code never changes them.
var (
	manifestTimeout = manifestRequestTimeout
	artifactTimeout = artifactRequestTimeout
)

// ErrInstalling rejects creates and snapshot transfers once the installation
// started.
var ErrInstalling = errors.New("update: an agent update is installing")

// ErrRunningRevoked rejects creates while the running version is revoked.
var ErrRunningRevoked = errors.New("update: the running agent version is revoked")

// ErrSuperseded rejects an update command that a newer update or withdrawal
// command overtook before it recorded its final state or queued its artifact.
var ErrSuperseded = errors.New("update: a newer update command superseded this one")

// ErrRemoving rejects new update commands during device removal.
var ErrRemoving = errors.New("update: device removal has started")

// ErrRemovalAborted reports that device removal interrupted an admitted update command.
var ErrRemovalAborted = errors.New("update: device removal interrupted the update")

var errStaleArtifactAuthorization = errors.New("update: the accepted release manifest changed after the artifact was authorized")

// Options configure an Updater.
type Options struct {
	Store       *store.Store
	HTTP        *http.Client
	ManifestURL string
	Keys        []ed25519.PublicKey
	Platform    string
	Running     string
	Installer   Installer
	// Busy reports sandboxes in creating or running state, paused sandboxes
	// whose VM is in memory, and sandboxes in deleting state whose VM stop is
	// not confirmed. Snapshot transfers, and restores and snapshots of a saved
	// memory state, are not part of it: they reserve the device with Updater.BeginTransfer.
	Busy func() bool
	// Restart ends the agent process after an installation, so the service
	// manager starts the new executable. It runs under the updater lock and
	// must return promptly without calling the updater.
	Restart func()
	Logger  *slog.Logger
}

type abandonedArtifact struct {
	path      string
	withdrawn bool
	// startup marks a file that an earlier process left behind. Download
	// names restart at order 1 in a new process, so the path can later equal
	// the path of an artifact that this process owns.
	startup bool
}

// Updater runs the update flow. It is safe for concurrent use.
type Updater struct {
	opts           Options
	removeArtifact func(string) error
	// readUpdateDir lists the update directory; tests replace it to inject
	// listing failures.
	readUpdateDir func(string) ([]os.DirEntry, error)
	// lstatArtifact inspects a startup leftover before a retry removes it;
	// nil means os.Lstat. Tests replace it to inject inspection failures.
	lstatArtifact func(string) (fs.FileInfo, error)

	mu             sync.Mutex
	state          ownsandv1.AgentUpdateState
	target         string
	artifact       string
	revokedRunning bool
	removing       bool
	installDone    chan struct{} // Non-nil from installation admission until failure or restart.
	creating       int
	transfers      int
	wake           chan struct{}
	// artifactManifest identifies the manifest that authorized the queued artifact.
	artifactManifest store.ManifestCheckpoint
	acceptedManifest store.ManifestCheckpoint
	// artifactCleanup holds files that no longer belong to a queued or
	// admitted update. Each command has a unique, order-scoped path.
	artifactCleanup []abandonedArtifact
	// startupScanPending is set when the startup listing of the update
	// directory failed. The periodic cleanup lists the directory again.
	startupScanPending bool
	// installing is the artifact that the admitted installation owns.
	installing string
	// pendingClearOwed is set when an installer error left the PendingUpdate
	// record in agent.json because its clear failed. The next start would
	// restore a FAILED state for that target even after a later pin or
	// withdrawal settled it, so reconcilePendingClearLocked clears the record
	// before such a command is accepted.
	pendingClearOwed bool
	// issued is the last order handed out by NextOrder; applied is the order
	// of the newest update or withdrawal command that took effect. Commands
	// run in their own goroutines, so the order is what lets a late older
	// command, and the download that it started, lose against a newer one.
	issued  uint64
	applied uint64
}

// New removes abandoned downloads and abandoned executable staging files,
// confirms the recorded installation and
// restores a verified revocation that applies to the running version.
func New(opts Options) (*Updater, error) {
	return newWithFileSeams(opts, os.ReadDir, os.Remove)
}

// newWithFileSeams is the constructor that New shares with the tests. The
// tests inject readUpdateDir and removeArtifact so that the startup scan
// itself, which runs before the constructor returns, can hit a failure.
func newWithFileSeams(opts Options, readUpdateDir func(string) ([]os.DirEntry, error), removeArtifact func(string) error) (*Updater, error) {
	if opts.HTTP == nil {
		opts.HTTP = http.DefaultClient
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	u := &Updater{opts: opts, removeArtifact: removeArtifact, readUpdateDir: readUpdateDir, state: ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE, wake: make(chan struct{}, 1)}
	u.mu.Lock()
	u.removeAbandonedArtifactsLocked()
	u.mu.Unlock()
	if cleaner, ok := opts.Installer.(stagingCleaner); ok {
		cleaner.CleanupStaging(opts.Logger)
	}
	st, err := opts.Store.LoadAgent()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if st != nil && st.ReleaseManifest != nil {
		u.acceptedManifest = *st.ReleaseManifest
	}
	if st != nil && st.PendingUpdate != nil {
		pending := *st.PendingUpdate
		if c, err := semver.CompareStrings(pending.TargetVersion, opts.Running); err == nil && c == 0 {
			opts.Logger.Info("agent update installed", "version", opts.Running, "previous_version", pending.PreviousVersion)
		} else {
			u.state = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_FAILED
			u.target = pending.TargetVersion
			opts.Logger.Error("agent update did not take effect", "target_version", pending.TargetVersion, "running_version", opts.Running)
		}
		if _, err := opts.Store.UpdateAgent(func(a *store.AgentState) error { a.PendingUpdate = nil; return nil }); err != nil {
			return nil, err
		}
	}
	if st != nil && revocationApplies(st.RunningRevocation, opts.Running) {
		u.revokedRunning = true
		u.state = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_REVOKED_PENDING_IDLE
		u.target = st.RunningRevocation.TargetVersion
		opts.Logger.Info("restored agent update revocation", "running_version", opts.Running, "target_version", u.target)
	}
	return u, nil
}

func revocationApplies(record *store.RunningRevocation, running string) bool {
	if record == nil {
		return false
	}
	comparison, err := semver.CompareStrings(record.Version, running)
	return err == nil && comparison == 0
}

// These patterns match the file names from download and store.WriteFileAtomic,
// including names with newlines that older agents could download.
var (
	artifactName     = regexp.MustCompile(`(?s)^ownsand-agent-.+-[0-9]+$`)
	artifactTempName = regexp.MustCompile(`(?s)^\.ownsand-agent-.+-[0-9]+\.tmp-[0-9]+$`)
)

// The queue lives in memory, so a new process cannot install files left by
// an earlier one. Each state directory belongs to one running agent.
// A listing failure sets startupScanPending and a removal failure tracks the
// path as a startup leftover, so the periodic cleanup retries both. The
// caller holds u.mu, which also covers every download write, so the scan
// never sees a file that a running command has not published yet.
func (u *Updater) removeAbandonedArtifactsLocked() {
	dir := u.opts.Store.Path(store.UpdateDir)
	entries, err := u.readUpdateDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// On Windows, ReadDir also returns ErrNotExist for a regular file.
			if _, statErr := os.Lstat(dir); errors.Is(statErr, fs.ErrNotExist) {
				u.startupScanPending = false
				return
			}
		}
		u.startupScanPending = true
		u.opts.Logger.Warn("update directory listing failed", "error", err)
		return
	}
	u.startupScanPending = false
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !(artifactName.MatchString(name) || artifactTempName.MatchString(name)) {
			continue
		}
		path := filepath.Join(dir, name)
		if u.ownsArtifactLocked(path) {
			// A new process reuses an earlier name: this file is not abandoned.
			continue
		}
		size := int64(-1)
		if info, err := entry.Info(); err == nil {
			size = info.Size()
		}
		if err := u.removeArtifact(path); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				u.opts.Logger.Warn("abandoned update artifact removal failed", "name", name, "error", err)
				u.trackStartupArtifactLocked(path)
			}
			continue
		}
		u.opts.Logger.Info("abandoned update artifact removed", "name", name, "size_bytes", size)
	}
}

// ownsArtifactLocked reports whether path is the queued or the installing
// artifact of this process. The caller holds u.mu.
func (u *Updater) ownsArtifactLocked(path string) bool {
	return path != "" && (path == u.artifact || path == u.installing)
}

func (u *Updater) trackStartupArtifactLocked(path string) {
	if slices.ContainsFunc(u.artifactCleanup, func(a abandonedArtifact) bool { return a.path == path }) {
		return
	}
	u.artifactCleanup = append(u.artifactCleanup, abandonedArtifact{path: path, startup: true})
}

// State returns the update state and the target version for heartbeats.
func (u *Updater) State() (ownsandv1.AgentUpdateState, string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state, u.target
}

// BeginCreate admits a create command. Creates and the installation are
// mutually exclusive.
func (u *Updater) BeginCreate() (func(), error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.installDone != nil {
		return nil, ErrInstalling
	}
	if u.revokedRunning {
		return nil, ErrRunningRevoked
	}
	u.creating++
	return func() {
		u.mu.Lock()
		u.creating--
		u.mu.Unlock()
		u.poke()
	}, nil
}

// BeginTransfer admits a snapshot export or import, or the restore or snapshot of
// a saved memory state. Transfers and the installation use the same mutex. An admitted transfer blocks installation
// until its release function runs. Once an installation starts, BeginTransfer
// returns ErrInstalling before the caller does any transfer I/O.
func (u *Updater) BeginTransfer() (func(), error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.installDone != nil {
		return nil, ErrInstalling
	}
	u.transfers++
	var once sync.Once
	return func() {
		once.Do(func() {
			u.mu.Lock()
			u.transfers--
			u.mu.Unlock()
			u.poke()
		})
	}, nil
}

func (u *Updater) poke() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

// NextOrder returns the order of the next update or withdrawal command. The
// agent takes it synchronously when it receives the command, before the
// command runs in its own goroutine, so the order is the receive order.
func (u *Updater) NextOrder() uint64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.issued++
	return u.issued
}

// FenceForRemoval closes update admission for the life of the process and
// drops the queued artifact. It returns the completion signal for an admitted
// installation, or nil if there is none.
func (u *Updater) FenceForRemoval() <-chan struct{} {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.removing = true
	u.clearPendingLocked()
	return u.installDone
}

// commandInvalidationLocked checks an already admitted update command.
func (u *Updater) commandInvalidationLocked(order uint64) error {
	if u.removing {
		return ErrRemovalAborted
	}
	if u.applied != order {
		return ErrSuperseded
	}
	return nil
}

// setStateFor updates the state only while the command remains current.
func (u *Updater) setStateFor(order uint64, s ownsandv1.AgentUpdateState, target string) error {
	u.mu.Lock()
	if err := u.commandInvalidationLocked(order); err != nil {
		u.mu.Unlock()
		return err
	}
	// Only a verified manifest can replace the recovery target or lift the gate.
	if u.revokedRunning {
		u.mu.Unlock()
		return nil
	}
	u.state, u.target = s, target
	u.mu.Unlock()
	u.opts.Logger.Info("agent update state", "update_state", s.String(), "target_version", target)
	return nil
}

// clearPendingLocked drops the queued artifact and starts cleanup of its file.
// The caller holds u.mu.
func (u *Updater) clearPendingLocked() {
	if u.artifact == "" {
		return
	}
	path := u.artifact
	u.artifact = ""
	u.cleanupArtifactLocked(path)
}

func (u *Updater) cleanupArtifactLocked(path string) {
	if err := u.removeArtifact(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		u.opts.Logger.Warn("abandoned update artifact removal failed", "path", path, "error", err)
		u.artifactCleanup = append(u.artifactCleanup, abandonedArtifact{path: path})
	}
}

// keepRunningRevocationLocked closes the create gate without changing a
// previously recorded recovery target. The caller holds u.mu.
func (u *Updater) keepRunningRevocationLocked(target string) {
	if !u.revokedRunning {
		u.revokedRunning = true
		u.state, u.target = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_REVOKED_PENDING_IDLE, target
	}
}

type downloadStatusError int

func (e downloadStatusError) Error() string {
	return fmt.Sprintf("update: download returned HTTP %d", e)
}

// downloadError retains the original error for cancellation and retry checks.
// Its text uses only safe details because HTTP errors can embed credentials
// from the request URL or from a redirect, including in nested error text.
type downloadError struct {
	message string
	cause   error
}

func (e *downloadError) Error() string { return e.message }
func (e *downloadError) Unwrap() error { return e.cause }

func safeDownloadError(err error, operation string) error {
	message := operation
	var urlErr *url.Error
	var dnsErr *net.DNSError
	var socketErr syscall.Errno
	var networkErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		message += ": " + context.Canceled.Error()
	case errors.As(err, &dnsErr):
		message += ": DNS lookup failed"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &networkErr) && networkErr.Timeout():
		message += ": timed out"
	case errors.As(err, &socketErr):
		message += ": " + socketErr.Error()
	case errors.Is(err, io.ErrUnexpectedEOF):
		message += ": " + io.ErrUnexpectedEOF.Error()
	case errors.Is(err, io.EOF):
		message += ": " + io.EOF.Error()
	case errors.As(err, &urlErr):
		// net/http flattens the malformed Location and its parse error
		// into text. Keep only the fixed diagnosis until it has a type.
		if strings.HasPrefix(urlErr.Err.Error(), "failed to parse Location header ") {
			message = "invalid download redirect location"
		} else {
			message = fmt.Sprintf("%s (%T)", operation, urlErr.Err)
		}
	default:
		message = fmt.Sprintf("%s (%T)", operation, err)
	}
	return &downloadError{message: message, cause: err}
}

// fetch downloads url within timeout. The deadline derives from ctx, so
// cancelling ctx still interrupts the request at once. A deadline error is a
// net.Error with Timeout() true (the HTTP client wraps it in *url.Error), which
// transientArtifactError treats as retryable; ctx.Err() stays nil in that case.
func (u *Updater) fetch(ctx context.Context, url string, limit int64, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, &downloadError{message: "invalid download URL", cause: err}
	}
	resp, err := u.opts.HTTP.Do(req)
	if err != nil {
		return nil, safeDownloadError(err, "download request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, downloadStatusError(resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, safeDownloadError(err, "download response read failed")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("update: download is larger than its limit")
	}
	return data, nil
}

func transientArtifactError(err error) bool {
	var status downloadStatusError
	if errors.As(err, &status) {
		switch int(status) {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		default:
			return false
		}
	}
	var networkError net.Error
	return (errors.As(err, &networkError) && networkError.Timeout()) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || transientSocketError(err)
}

func (u *Updater) fetchArtifact(ctx context.Context, url, target string, order uint64) ([]byte, error) {
	data, err := u.fetch(ctx, url, MaxArtifactBytes, artifactTimeout)
	if err == nil || !transientArtifactError(err) {
		return data, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u.opts.Logger.Info("agent update artifact download will retry", "target_version", target, "delay", artifactRetryDelay)
	timer := time.NewTimer(artifactRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
	}

	u.mu.Lock()
	invalidated := u.commandInvalidationLocked(order)
	u.mu.Unlock()
	if invalidated != nil {
		return nil, invalidated
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return u.fetch(ctx, url, MaxArtifactBytes, artifactTimeout)
}

// Handle runs an update command up to the verified download. The
// installation waits until the device is idle; Run performs it.
func (u *Updater) Handle(ctx context.Context, cmd *ownsandv1.UpdateAgentCommand) error {
	return u.HandleOrdered(ctx, cmd, u.NextOrder())
}

// HandleOrdered is Handle for a command with an order from NextOrder.
func (u *Updater) HandleOrdered(ctx context.Context, cmd *ownsandv1.UpdateAgentCommand, order uint64) error {
	target := cmd.GetTargetVersion()
	u.mu.Lock()
	if u.removing {
		u.mu.Unlock()
		return ErrRemoving
	}
	if u.installDone != nil {
		u.mu.Unlock()
		return ErrInstalling
	}
	if order < u.applied {
		u.mu.Unlock()
		u.opts.Logger.Info("agent update command superseded", "target_version", target, "order", order)
		return ErrSuperseded
	}
	comparison, comparisonErr := semver.CompareStrings(target, u.opts.Running)
	// A pin to the running version acts as a withdrawal. Keep signed
	// revocation recovery even if the control plane has not learned of it.
	if u.revokedRunning && comparisonErr == nil && comparison == 0 {
		u.mu.Unlock()
		return ErrRunningRevoked
	}
	// A pin must remove an owed PendingUpdate record before it takes effect.
	// If the clear fails, the pin is rejected and the command order and the
	// queued artifact stay as they were.
	if comparisonErr == nil && comparison == 0 {
		if err := u.reconcilePendingClearLocked(); err != nil {
			u.mu.Unlock()
			return err
		}
	}
	// An admitted command supersedes the queued artifact. A failed or
	// same-version target must not install the stale artifact.
	u.applied = order
	u.clearPendingLocked()
	u.mu.Unlock()
	return u.prepareAdmittedUpdate(ctx, cmd, order, comparison, comparisonErr)
}

func (u *Updater) prepareAdmittedUpdate(ctx context.Context, cmd *ownsandv1.UpdateAgentCommand, order uint64, comparison int, comparisonErr error) error {
	target := cmd.GetTargetVersion()
	// An invalid target still clears the queued artifact if its command
	// passed the order check.
	if _, err := semver.Parse(target); err != nil {
		if invalidated := u.setStateFor(order, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_FAILED, target); invalidated != nil {
			return invalidated
		}
		return err
	}
	if comparisonErr == nil && comparison == 0 {
		return u.setStateFor(order, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE, "")
	}
	if u.opts.ManifestURL == "" {
		if err := u.setStateFor(order, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_FAILED, target); err != nil {
			return err
		}
		return errors.New("update: no release manifest URL is configured")
	}
	if err := u.setStateFor(order, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_DOWNLOADING, target); err != nil {
		return err
	}
	download, err := u.download(ctx, target, order)
	if err == nil {
		err = u.queueVerified(ctx, order, target, download)
	}
	if err != nil {
		if invalidated := u.setStateFor(order, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_FAILED, target); invalidated != nil {
			return invalidated
		}
		u.opts.Logger.Error("agent update preparation failed", "target_version", target, "error", err)
		return err
	}
	// The control plane decides lower targets: a pinned version or a
	// revocation recovery. The agent cannot see the organization policy,
	// so it installs the verified target that the control plane sent.
	if comparisonErr == nil && comparison < 0 {
		u.opts.Logger.Info("agent update installs a lower version", "target_version", target, "revocation_recovery", cmd.GetRevocationRecovery())
	}
	return nil
}

// queueVerified holds the updater lock through the disk write and queue
// publication. The last context check decides whether the update can pass
// from the channel command to the process-level installer.
func (u *Updater) queueVerified(ctx context.Context, order uint64, target string, download verifiedDownload) error {
	u.mu.Lock()
	if err := u.commandInvalidationLocked(order); err != nil {
		u.mu.Unlock()
		u.opts.Logger.Info("agent update download discarded", "target_version", target, "order", order)
		return err
	}
	if err := ctx.Err(); err != nil {
		u.mu.Unlock()
		return err
	}
	if download.manifest != u.acceptedManifest {
		u.mu.Unlock()
		return errStaleArtifactAuthorization
	}
	// Each command has a unique artifact path.
	path := u.opts.Store.Path(store.UpdateDir, fmt.Sprintf("ownsand-agent-%s-%d", target, order))
	if err := store.WriteFileAtomic(path, download.data, 0o700); err != nil {
		u.mu.Unlock()
		return err
	}
	if err := ctx.Err(); err != nil {
		u.cleanupArtifactLocked(path)
		u.mu.Unlock()
		return err
	}
	u.artifact = path
	u.artifactManifest = download.manifest
	u.target = target
	if u.revokedRunning {
		u.state = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_REVOKED_PENDING_IDLE
	} else {
		u.state = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE
	}
	state := u.state
	u.mu.Unlock()
	u.opts.Logger.Info("agent update verified", "target_version", target, "update_state", state.String())
	u.poke()
	return nil
}

// Withdraw drops the queued update and invalidates a download that is still
// running, so the installer is not called for a target that the control
// plane withdrew. It runs under the updater lock, which TryInstall also
// holds when it starts the installation: a withdrawal before that point
// prevents the installation; after it, the withdrawal returns ErrInstalling
// and changes nothing, because an installation that started cannot be taken
// back. While the running version is revoked it also changes nothing and
// returns ErrRunningRevoked, because the revocation recovery must proceed.
func (u *Updater) Withdraw() error {
	return u.WithdrawOrdered(u.NextOrder())
}

// WithdrawOrdered is Withdraw for a command with an order from NextOrder.
func (u *Updater) WithdrawOrdered(order uint64) error {
	u.mu.Lock()
	if u.removing {
		u.mu.Unlock()
		return ErrRemoving
	}
	if u.installDone != nil {
		// Capture the target while holding u.mu.
		target := u.target
		u.mu.Unlock()
		u.opts.Logger.Warn("agent update withdrawal too late", "reason", "installing", "target_version", target)
		return ErrInstalling
	}
	if u.revokedRunning {
		u.mu.Unlock()
		u.opts.Logger.Warn("agent update withdrawal ignored", "reason", "running_version_revoked", "running_version", u.opts.Running)
		return ErrRunningRevoked
	}
	if order < u.applied {
		// A newer update command already replaced the state that this
		// withdrawal refers to.
		u.mu.Unlock()
		u.opts.Logger.Info("agent update withdrawal superseded", "order", order)
		return nil
	}
	// Settle only after the stale pending record is gone: a failed clear
	// returns the error and leaves the state and the queued artifact as they were.
	if err := u.reconcilePendingClearLocked(); err != nil {
		u.mu.Unlock()
		return err
	}
	u.applied = order
	previous, target := u.state, u.target
	if u.artifact != "" {
		u.artifactCleanup = append(u.artifactCleanup, abandonedArtifact{path: u.artifact, withdrawn: true})
		u.artifact = ""
	}
	u.state, u.target = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE, ""
	err := u.retryArtifactCleanupLocked(true)
	u.mu.Unlock()
	if err != nil {
		return fmt.Errorf("update: remove withdrawn artifact: %w", err)
	}
	u.opts.Logger.Info("agent update withdrawn", "previous_update_state", previous.String(), "withdrawn_target_version", target)
	return nil
}

// startupLeftoverGoneLocked inspects the path of a startup leftover without
// following symlinks. It reports true when the record must be dropped without
// a removal call: the path is absent, or it is no longer a regular file. A
// non-nil error means the inspection failed, so the record stays pending.
func (u *Updater) startupLeftoverGoneLocked(path string) (bool, error) {
	lstat := u.lstatArtifact
	if lstat == nil {
		lstat = os.Lstat
	}
	info, err := lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() {
		u.opts.Logger.Warn("startup update artifact is no longer a regular file; keeping it", "path", path, "mode", info.Mode().String())
		return true, nil
	}
	return false, nil
}

// An explicit withdrawal reports only failures for withdrawn artifacts.
// The updater's periodic retry also handles the other abandoned files.
func (u *Updater) retryArtifactCleanupLocked(withdrawnOnly bool) error {
	var cleanupErr error
	if !withdrawnOnly && u.startupScanPending {
		u.removeAbandonedArtifactsLocked()
	}
	u.artifactCleanup = slices.DeleteFunc(u.artifactCleanup, func(artifact abandonedArtifact) bool {
		if withdrawnOnly && !artifact.withdrawn {
			return false
		}
		if artifact.startup && u.ownsArtifactLocked(artifact.path) {
			// The path now belongs to this process; drop the stale record.
			return true
		}
		if artifact.startup {
			// The startup scan removes only regular files, so inspect the
			// path again: a directory, symlink or other entry that replaced
			// the leftover since the failed removal is not ours to remove.
			drop, err := u.startupLeftoverGoneLocked(artifact.path)
			if err != nil {
				u.opts.Logger.Warn("startup update artifact inspection failed", "path", artifact.path, "error", err)
				if cleanupErr == nil {
					cleanupErr = err
				}
				return false
			}
			if drop {
				return true
			}
		}
		if err := u.removeArtifact(artifact.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			message := "agent update artifact cleanup retry failed"
			if withdrawnOnly {
				message = "withdrawn update artifact removal failed"
			}
			u.opts.Logger.Warn(message, "path", artifact.path, "error", err)
			if cleanupErr == nil {
				cleanupErr = err
			}
			return false
		}
		if !withdrawnOnly {
			u.opts.Logger.Info("agent update artifact cleanup completed", "path", artifact.path)
		}
		return true
	})
	return cleanupErr
}

type manifestRejectReason string

const (
	manifestOlderSequence      manifestRejectReason = "older_sequence"
	manifestConflictingContent manifestRejectReason = "conflicting_content"
	manifestMissingSequence    manifestRejectReason = "missing_sequence"
)

// A callback error skips the atomic write in Store.UpdateAgent.
var errManifestAlreadyAccepted = errors.New("update: release manifest checkpoint already matches")

// acceptManifest persists the verified manifest checkpoint and, while the
// command is still current, the running-version decision for that manifest in
// one Store.UpdateAgent write inside one u.mu critical section. A crash or a
// competing command therefore cannot leave a checkpoint without its decision.
// A superseded command still advances the checkpoint, but it returns
// ErrSuperseded without touching the saved decision or the in-memory state.
func (u *Updater) acceptManifest(checkpoint store.ManifestCheckpoint, order uint64, target string, runningRevoked bool) error {
	var acceptedSequence uint64
	var reason manifestRejectReason
	var writeCheckpoint bool

	// Fence the write against device removal. Command order governs the
	// revocation decision and artifact use, but every verified download can
	// advance the checkpoint.
	u.mu.Lock()
	if u.removing {
		u.mu.Unlock()
		return ErrRemovalAborted
	}
	current := u.commandInvalidationLocked(order) == nil
	_, err := u.opts.Store.UpdateAgent(func(st *store.AgentState) error {
		accepted := st.ReleaseManifest
		if accepted != nil {
			acceptedSequence = accepted.Sequence
		}
		switch {
		case checkpoint.Sequence == 0:
			reason = manifestMissingSequence
			return ErrManifestNoSequence
		case checkpoint.Sequence < acceptedSequence:
			reason = manifestOlderSequence
			return ErrManifestRollback
		case checkpoint.Sequence == acceptedSequence:
			if checkpoint.SHA256 != accepted.SHA256 {
				reason = manifestConflictingContent
				return ErrManifestRollback
			}
		default:
			st.ReleaseManifest = &checkpoint
			writeCheckpoint = true
		}
		changed := writeCheckpoint
		if current && (runningRevoked || u.revokedRunning) {
			if runningRevoked {
				want := store.RunningRevocation{Version: u.opts.Running, TargetVersion: target}
				if st.RunningRevocation == nil || *st.RunningRevocation != want {
					st.RunningRevocation = &want
					changed = true
				}
			} else if revocationApplies(st.RunningRevocation, u.opts.Running) {
				st.RunningRevocation = nil
				changed = true
			}
		}
		if !changed {
			return errManifestAlreadyAccepted
		}
		return nil
	})
	alreadyAccepted := errors.Is(err, errManifestAlreadyAccepted)
	if err == nil || alreadyAccepted {
		u.acceptedManifest = checkpoint
		if current {
			state := ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_DOWNLOADING
			if runningRevoked {
				state = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_REVOKED_PENDING_IDLE
			}
			u.revokedRunning = runningRevoked
			u.state, u.target = state, target
		}
	} else if reason == "" && current && runningRevoked {
		// A verified revocation must close the gate even if it cannot survive
		// a restart. Keep any previous recovery target on failure.
		u.keepRunningRevocationLocked(target)
	}
	u.mu.Unlock()

	switch {
	case reason != "":
		u.opts.Logger.Error("release manifest rejected", "manifest_sequence", checkpoint.Sequence,
			"accepted_sequence", acceptedSequence, "reason", reason)
		return err
	case err != nil && !alreadyAccepted:
		return fmt.Errorf("update: store release manifest checkpoint and running-version revocation: %w", err)
	}
	if writeCheckpoint {
		u.opts.Logger.Info("release manifest accepted", "manifest_sequence", checkpoint.Sequence)
	}
	if !current {
		return ErrSuperseded
	}
	u.opts.Logger.Info("agent update state", "target_version", target, "running_revoked", runningRevoked)
	return nil
}

type verifiedDownload struct {
	data     []byte
	manifest store.ManifestCheckpoint
}

func (u *Updater) download(ctx context.Context, target string, order uint64) (verifiedDownload, error) {
	manifest, err := u.fetch(ctx, u.opts.ManifestURL, maxManifestBytes, manifestTimeout)
	if err != nil {
		return verifiedDownload{}, fmt.Errorf("update: download manifest: %w", err)
	}
	sigText, err := u.fetch(ctx, u.opts.ManifestURL+".sig", MaxSignatureBytes, manifestTimeout)
	if err != nil {
		return verifiedDownload{}, fmt.Errorf("update: download manifest signature: %w", err)
	}
	sig, err := DecodeSignature(sigText)
	if err != nil {
		return verifiedDownload{}, err
	}
	keys := append(append([]ed25519.PublicKey{}, BuiltinKeys...), u.opts.Keys...)
	m, err := Verify(manifest, sig, keys)
	if err != nil {
		return verifiedDownload{}, err
	}
	digest := sha256.Sum256(manifest)
	checkpoint := store.ManifestCheckpoint{Sequence: m.Sequence, SHA256: hex.EncodeToString(digest[:])}
	runningRevoked := m.Revoked(u.opts.Running)
	if err := u.acceptManifest(checkpoint, order, target, runningRevoked); err != nil {
		return verifiedDownload{}, err
	}
	if m.Revoked(target) {
		return verifiedDownload{}, ErrRevoked
	}
	art, err := m.Artifact(target, u.opts.Platform)
	if err != nil {
		return verifiedDownload{}, err
	}
	data, err := u.fetchArtifact(ctx, art.URL, target, order)
	if err != nil {
		return verifiedDownload{}, fmt.Errorf("update: download artifact: %w", err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != art.SHA256 {
		return verifiedDownload{}, ErrHashMismatch
	}
	return verifiedDownload{data: data, manifest: checkpoint}, nil
}

// TryInstall installs a verified update when the device is idle and no
// create or snapshot transfer runs. It reports whether it installed.
func (u *Updater) TryInstall() (bool, error) {
	return u.tryInstall(context.Background())
}

func (u *Updater) tryInstall(ctx context.Context) (bool, error) {
	u.mu.Lock()
	if u.removing || u.artifact == "" || u.installDone != nil || u.creating > 0 || u.transfers > 0 || (u.opts.Busy != nil && u.opts.Busy()) {
		u.mu.Unlock()
		return false, nil
	}
	// Cancellation leaves the queued artifact for startup cleanup.
	if ctx.Err() != nil {
		u.mu.Unlock()
		return false, nil
	}
	if u.artifactManifest != u.acceptedManifest {
		u.clearPendingLocked()
		u.setInstallFailureLocked()
		u.mu.Unlock()
		return false, errStaleArtifactAuthorization
	}
	// The admitted installation owns the file until it finishes.
	u.installDone = make(chan struct{})
	u.state = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_INSTALLING
	target, artifact := u.target, u.artifact
	u.artifact = ""
	u.installing = artifact
	u.mu.Unlock()
	u.opts.Logger.Info("agent update installing", "target_version", target)
	if _, err := u.opts.Store.UpdateAgent(func(a *store.AgentState) error {
		a.PendingUpdate = &store.PendingUpdate{TargetVersion: target, PreviousVersion: u.opts.Running}
		return nil
	}); err != nil {
		u.finishInstall(target, artifact, false)
		return false, err
	}
	if err := u.opts.Installer.Install(artifact); err != nil {
		clearErr := u.clearPendingUpdateRecord()
		if clearErr != nil {
			u.opts.Logger.Error("agent update pending record clear failed after an installer error; it is retried before a later command settles the target",
				"target_version", target, "error", clearErr)
		}
		// installDone is still set here, so no command can run between this
		// write and finishInstall.
		u.mu.Lock()
		u.pendingClearOwed = clearErr != nil
		u.mu.Unlock()
		u.finishInstall(target, artifact, false)
		return false, fmt.Errorf("update: install: %w", err)
	}
	u.finishInstall(target, artifact, true)
	return true, nil
}

// clearPendingUpdateRecord removes the PendingUpdate record from agent.json.
func (u *Updater) clearPendingUpdateRecord() error {
	_, err := u.opts.Store.UpdateAgent(func(a *store.AgentState) error { a.PendingUpdate = nil; return nil })
	return err
}

// reconcilePendingClearLocked retries a PendingUpdate clear that failed after
// an installer error. A command that settles the target calls it before it
// changes the state, and fails with the returned error while the record
// remains, so the settle never reports success that a restart would undo. The
// caller holds u.mu.
func (u *Updater) reconcilePendingClearLocked() error {
	if !u.pendingClearOwed {
		return nil
	}
	if err := u.clearPendingUpdateRecord(); err != nil {
		u.opts.Logger.Error("agent update pending record clear retry failed", "error", err)
		return fmt.Errorf("update: clear pending update record: %w", err)
	}
	u.pendingClearOwed = false
	u.opts.Logger.Info("agent update pending record cleared")
	return nil
}

// finishInstall signals completion after the installer, its state writes and
// its artifact cleanup have finished.
func (u *Updater) finishInstall(target, artifact string, installed bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	defer close(u.installDone)
	u.installing = ""
	u.cleanupArtifactLocked(artifact)
	if installed {
		if u.removing {
			u.opts.Logger.Info("agent update installed during device removal", "target_version", target)
		} else {
			u.opts.Logger.Info("agent update installed; restarting", "target_version", target)
			if u.opts.Restart != nil {
				u.opts.Restart()
			}
		}
		return
	}
	u.installDone = nil
	u.setInstallFailureLocked()
	u.target = target
}

// setInstallFailureLocked reports a failed update and preserves the create
// gate for a revoked running version. The caller holds u.mu.
func (u *Updater) setInstallFailureLocked() {
	// revokedRunning is deliberately kept: it describes the running version
	// from a verified manifest, not the failed install attempt, so creates stay
	// blocked until a later install replaces the revoked version. The reported
	// state follows it: a device that runs a revoked version stays
	// REVOKED_PENDING_IDLE after the failure so the control plane keeps
	// placing no sandboxes on it, as for a failed download.
	if u.revokedRunning {
		u.state = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_REVOKED_PENDING_IDLE
	} else {
		u.state = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_FAILED
	}
}

// Run retries artifact cleanup every 10 seconds and checks for an update
// to install on the same tick and after each create.
func (u *Updater) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			u.mu.Lock()
			u.retryArtifactCleanupLocked(false)
			u.mu.Unlock()
		case <-u.wake:
		}
		if _, err := u.tryInstall(ctx); err != nil {
			u.opts.Logger.Error("agent update installation failed", "error", err)
		}
	}
}
