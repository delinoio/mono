// SPDX-License-Identifier: FSL-1.1-ALv2

// Package store owns the agent state directory. The identity file (device
// ID and Ed25519 private key) is kept apart from every other record, so the
// loss of sandbox records does not lose the identity. Every write replaces a
// file atomically (temporary file, fsync, rename).
//
// Layout:
//
//	identity.json             device ID, organization ID, private key (0600)
//	enrollment.lock           lock for enrollment, builds and cleanup (0600)
//	agent.json                control plane origin, state epoch, revision
//	                          counter, removal record, pending update
//	status.json               last status of the running agent (for `status`)
//	sandboxes/<id>.json       sandbox records with TTL deadlines
//	sandboxes/<id>.cleanup     pending failed-create cleanup markers
//	sandboxes/<id>/memory-state saved VM memory of a paused sandbox
//	snapshots/<id>/           snapshot record and content
//	execs.json                exec_id records for at-most-once execution
//	vms/<sandbox-id>/         runtime-owned VM files (disks, memory state)
//	images/                   base images
//	update/                   downloaded release artifacts
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/internal/atomicfile"
	"github.com/delinoio/mono/internal/fsutil"
)

// removeAll deletes a tree for the Store. It is fsutil.RemoveAll, which also
// deletes a snapshot copy that kept the read-only directory modes of its
// source. It is a variable so that a test can make one removal fail: a
// read-only directory inside the tree no longer fails it. Production code
// never assigns it.
var removeAll = fsutil.RemoveAll

// replaceSnapshotFile promotes a staged snapshot record. It is a variable only
// so that tests can inject a rename failure through SetReplaceFileForTest.
var replaceSnapshotFile = func(ctx context.Context, oldPath, newPath string) error {
	return atomicfile.ReplaceContext(ctx, oldPath, newPath, replaceRetryTimeout)
}

// removeFile deletes one file for the Store. It is a seam so that a test can
// inject a removal failure for an abandoned transfer archive.
var removeFile = os.Remove

// File and directory names inside the state directory.
const (
	IdentityFile   = "identity.json"
	AgentFile      = "agent.json"
	StatusFile     = "status.json"
	ExecsFile      = "execs.json"
	SandboxesDir   = "sandboxes"
	SnapshotsDir   = "snapshots"
	VMsDir         = "vms"
	ImagesDir      = "images"
	UpdateDir      = "update"
	snapshotRecord = "record.json"
	stagedSnapshot = ".record.pending"

	sandboxCleanupSuffix = ".cleanup"
)

// ErrNotFound reports a missing record.
var ErrNotFound = errors.New("store: record not found")

// ErrUntrustedStateDir reports a state path that the agent refuses to use: it
// fails the trust checks of the host operating system, or it names a filesystem
// or volume root.
var ErrUntrustedStateDir = errors.New("store: untrusted state path")

// StatePathReason identifies why the agent rejected a state path.
type StatePathReason string

const (
	StatePathReparsePoint   StatePathReason = "reparse point"
	StatePathUntrustedOwner StatePathReason = "untrusted owner"
	StatePathNotDirectory   StatePathReason = "not a directory"
	StatePathNotRegularFile StatePathReason = "not a regular file"
	StatePathMultipleLinks  StatePathReason = "multiple hard links"
	StatePathVolumeRoot     StatePathReason = "volume root"
	StatePathFilesystemRoot StatePathReason = "filesystem root"
)

// StatePathError describes a rejected state path. OwnerSID is set only on
// Windows.
type StatePathError struct {
	Path             string
	Reason           StatePathReason
	OwnerSID         string
	ownerDescription string
}

func (e *StatePathError) Error() string {
	if e.Reason == StatePathUntrustedOwner {
		return fmt.Sprintf("%v: %q is owned by %s, but it must be owned by a trusted principal; take its ownership as an administrator or remove it", ErrUntrustedStateDir, e.Path, e.ownerDescription)
	}
	if e.Reason == StatePathVolumeRoot || e.Reason == StatePathFilesystemRoot {
		return fmt.Sprintf("%v: %q is a %s; configure a dedicated directory below it", ErrUntrustedStateDir, e.Path, e.Reason)
	}
	return fmt.Sprintf("%v: %q: %s", ErrUntrustedStateDir, e.Path, e.Reason)
}

func (e *StatePathError) Unwrap() error { return ErrUntrustedStateDir }

var stateSubdirs = [...]string{SandboxesDir, SnapshotsDir, VMsDir, ImagesDir, UpdateDir}

// Store is the agent state directory. It is safe for concurrent use.
type Store struct {
	dir        string
	unresolved bool
	mu         sync.Mutex
	// agentWriteHook observes or fails the agent.json write of UpdateAgent. It
	// is guarded by mu and only SetAgentWriteHookForTest assigns it.
	agentWriteHook func(data []byte) error
}

// OpenForRead returns a store without creating the state layout. Each read
// reports errors for its own path, including when the root cannot be resolved.
func OpenForRead(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("store: state directory is required")
	}
	resolved, err := resolveStateDir(dir)
	if err != nil {
		return &Store{dir: dir, unresolved: true}, nil
	}
	return &Store{dir: resolved}, nil
}

// Open creates the state directory and its subdirectories and restricts the
// directory to the service account: mode 0700 on Linux and macOS, where the
// effective user of the process must own each of these directories, and a
// protected ACL for SYSTEM and Administrators on Windows.
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("store: state directory is required")
	}
	resolved, err := resolveStateDir(dir)
	if err != nil {
		return nil, fmt.Errorf("store: resolve state directory %s: %w", dir, err)
	}
	if err := prepareStateLayout(resolved); err != nil {
		return nil, err
	}
	return &Store{dir: resolved}, nil
}

// Dir returns the state directory.
func (s *Store) Dir() string { return s.dir }

// Path returns a path inside the state directory.
func (s *Store) Path(elem ...string) string {
	if s.unresolved {
		// Keep the original traversal so the filesystem reports its error.
		if suffix := filepath.Join(elem...); suffix != "" {
			return s.dir + string(filepath.Separator) + suffix
		}
		return s.dir
	}
	return filepath.Join(append([]string{s.dir}, elem...)...)
}

// replaceRetryTimeout bounds the Windows rename retry of an atomic write and of
// PublishSnapshot while another program holds the destination open.
const replaceRetryTimeout = time.Second

// WriteFileAtomic replaces path with data: it writes a temporary file in the
// same directory, syncs it and renames it into place. On Windows the rename
// retries for up to one second while a reader holds the destination open.
func WriteFileAtomic(path string, data []byte, perm fs.FileMode) error {
	return writeFileAtomicObserved(path, data, perm, nil)
}

// writeFileAtomicObserved is WriteFileAtomic with an optional observer of the
// rename attempts. WriteFileAtomic uses it with a nil observer, so a test that
// passes an observer runs the same options (sync and retry bound) as the
// product and can wait for a real failed rename instead of sleeping.
func writeFileAtomicObserved(path string, data []byte, perm fs.FileMode, observe func(attempt int, err error)) error {
	return atomicfile.WriteFile(path, data, atomicfile.Options{
		Perm:                perm,
		Sync:                true,
		ReplaceRetryTimeout: replaceRetryTimeout,
		ObserveReplace:      observe,
	})
}

func (s *Store) writeJSON(path string, v any) error {
	data, err := encodeJSON(v)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, data, 0o600)
}

func encodeJSON(v any) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	return append(data, '\n'), err
}

func (s *Store) readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	return decodeJSON(path, data, err, v)
}

func decodeJSON(path string, data []byte, err error, v any) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("store: decode %s: %w", filepath.Base(path), err)
	}
	return nil
}

// validID rejects record IDs that could escape their directory.
func validID(id string) error {
	if id == "" || strings.ContainsAny(id, `/\.`) {
		return fmt.Errorf("store: invalid record ID %q", id)
	}
	return nil
}

// Identity is the device identity. Secret: the private key never leaves the
// device and is never logged.
type Identity struct {
	PendingOrganizationID string `json:"pending_organization_id,omitempty"`
	DeviceID              string `json:"device_id"`
	OrganizationID        string `json:"organization_id"`
	// PrivateKeySeed is the 32-byte Ed25519 seed.
	PrivateKeySeed []byte `json:"private_key_seed"`
}

// LoadIdentity reads the identity file.
func (s *Store) LoadIdentity() (*Identity, error) {
	var id *Identity
	if err := s.readJSON(s.Path(IdentityFile), &id); err != nil {
		return nil, err
	}
	if id == nil {
		return nil, fmt.Errorf("store: decode %s: expected an identity object, got null", IdentityFile)
	}
	return id, nil
}

// SaveIdentity writes the identity file with mode 0600.
func (s *Store) SaveIdentity(id *Identity) error {
	return s.writeJSON(s.Path(IdentityFile), id)
}

// SaveIdentityDurable saves the pending identity and, on Linux, flushes the
// resolved state directory and its ancestors before enrollment can spend the
// token. If a flush fails, it returns the error and keeps the key for retry.
func (s *Store) SaveIdentityDurable(id *Identity) error {
	if err := s.SaveIdentity(id); err != nil {
		return err
	}
	return s.SyncPendingIdentityDirectories()
}

// DeleteIdentity deletes the device key.
func (s *Store) DeleteIdentity() error {
	err := os.Remove(s.Path(IdentityFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// RemovalRecord records an authenticated removal notice and the progress
// of the clean-up.
type RemovalRecord struct {
	NoticeReceived bool `json:"notice_received"`
	CleanupDone    bool `json:"cleanup_done"`
	// Confirmed records that the control plane accepted the removal (or
	// reported the device as unknown after an earlier confirmation). Only the
	// local final deletion is left. The record stays in agent.json until the
	// identity and every other entry are gone, so a restart can finish the
	// deletion without the control plane. Records written by earlier agent
	// versions lack the field and keep the confirmation retry.
	Confirmed bool `json:"confirmed,omitempty"`
}

// PendingUpdate records an installed update that the next start confirms.
type PendingUpdate struct {
	TargetVersion   string `json:"target_version"`
	PreviousVersion string `json:"previous_version"`
}

// ManifestCheckpoint records the highest accepted release manifest sequence
// and the lowercase hex SHA-256 of the exact signed bytes.
type ManifestCheckpoint struct {
	Sequence uint64 `json:"sequence"`
	SHA256   string `json:"sha256"`
}

// RunningRevocation records a verified revocation and its recovery target.
type RunningRevocation struct {
	Version       string `json:"version"`
	TargetVersion string `json:"target_version"`
}

// AgentState is the agent record apart from the identity.
type AgentState struct {
	NewWorkPaused bool   `json:"new_work_paused,omitempty"`
	APIURL        string `json:"api_url"`
	// StateEpoch is a UUID v7 created when the agent starts with a lost or
	// reset state directory.
	StateEpoch string `json:"state_epoch"`
	// RevisionCounter is the last sandbox revision counter of the epoch.
	RevisionCounter   uint64              `json:"revision_counter"`
	Removal           RemovalRecord       `json:"removal"`
	PendingUpdate     *PendingUpdate      `json:"pending_update,omitempty"`
	RunningRevocation *RunningRevocation  `json:"running_revocation,omitempty"`
	ReleaseManifest   *ManifestCheckpoint `json:"release_manifest,omitempty"`
	// Limits and STUN URLs of the last configuration message.
	Limits   *Limits  `json:"limits,omitempty"`
	STUNURLs []string `json:"stun_urls,omitempty"`
}

// Limits mirrors DeviceLimits.
type Limits struct {
	VCPUCount             int32 `json:"vcpu_count"`
	MemoryMiB             int64 `json:"memory_mib"`
	DiskGiB               int64 `json:"disk_gib"`
	VCPUOvercommitPercent int32 `json:"vcpu_overcommit_percent"`
}

// LoadAgent reads agent.json. A top-level JSON null is an error, like in
// LoadIdentity, so callers never treat a hollowed file as an empty state.
func (s *Store) LoadAgent() (*AgentState, error) {
	var st *AgentState
	if err := s.readJSON(s.Path(AgentFile), &st); err != nil {
		return nil, err
	}
	if st == nil {
		return nil, fmt.Errorf("store: decode %s: expected an agent object, got null", AgentFile)
	}
	return st, nil
}

// UpdateAgent reads agent.json (empty when missing), applies fn and writes
// the result. Calls are serialized.
func (s *Store) UpdateAgent(fn func(*AgentState) error) (*AgentState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.LoadAgent()
	if errors.Is(err, ErrNotFound) {
		st, err = &AgentState{}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := fn(st); err != nil {
		return nil, err
	}
	data, err := encodeJSON(st)
	if err != nil {
		return nil, err
	}
	if s.agentWriteHook != nil {
		if err := s.agentWriteHook(data); err != nil {
			return nil, err
		}
	}
	if err := WriteFileAtomic(s.Path(AgentFile), data, 0o600); err != nil {
		return nil, err
	}
	return st, nil
}

// SaveStatus writes the status file of the running agent.
func (s *Store) SaveStatus(v any) error {
	return s.SaveStatusContext(context.Background(), v)
}

// SaveStatusContext writes the report. On Windows, ctx can cancel a wait
// for the publication lock or for another process to release the file.
func (s *Store) SaveStatusContext(ctx context.Context, v any) error {
	data, err := encodeJSON(v)
	if err != nil {
		return err
	}
	return writeStatusFile(ctx, s.Path(StatusFile), data)
}

// LoadStatus reads the status file into v.
func (s *Store) LoadStatus(v any) error {
	path := s.Path(StatusFile)
	data, err := readStatusFile(path)
	return decodeJSON(path, data, err, v)
}

// SaveSandbox writes one sandbox record.
func (s *Store) SaveSandbox(id string, v any) error {
	if err := validID(id); err != nil {
		return err
	}
	return s.writeJSON(s.Path(SandboxesDir, id+".json"), v)
}

// DeleteSandbox deletes one sandbox record.
func (s *Store) DeleteSandbox(id string) error {
	if err := validID(id); err != nil {
		return err
	}
	err := os.Remove(s.Path(SandboxesDir, id+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// MemoryStateDir returns the directory for the saved memory state of a paused
// sandbox. The runtime creates it.
func (s *Store) MemoryStateDir(id string) (string, error) {
	if err := validID(id); err != nil {
		return "", err
	}
	return s.Path(SandboxesDir, id, "memory-state"), nil
}

// SandboxFileDirs lists the sandbox IDs with a directory next to the sandbox
// records (see MemoryStateDir).
func (s *Store) SandboxFileDirs() ([]string, error) {
	entries, err := os.ReadDir(s.Path(SandboxesDir))
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() && validID(e.Name()) == nil {
			ids = append(ids, e.Name())
		}
	}
	return ids, nil
}

// DeleteSandboxFiles removes the files that the state directory keeps for a
// sandbox next to its record. Removing absent files succeeds.
func (s *Store) DeleteSandboxFiles(id string) error {
	if validID(id) != nil {
		// No file can exist for an ID that names no record.
		return nil
	}
	return removeAll(s.Path(SandboxesDir, id))
}

// LoadSandboxes decodes listed sandbox records that are still present.
func (s *Store) LoadSandboxes(decode func(data []byte) error) error {
	entries, err := os.ReadDir(s.Path(SandboxesDir))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := s.Path(SandboxesDir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				// ReadFile also reports a missing target for a dangling link.
				// Skip the record only if the directory entry itself is gone.
				if _, statErr := os.Lstat(path); errors.Is(statErr, fs.ErrNotExist) {
					continue
				}
			}
			return err
		}
		if err := decode(data); err != nil {
			return fmt.Errorf("store: decode sandbox record %s: %w", e.Name(), err)
		}
	}
	return nil
}

// SaveSandboxCleanup records a failed create before its sandbox record can
// become terminal and be acknowledged. v is the content of the marker, which
// outlives the record.
func (s *Store) SaveSandboxCleanup(id string, v any) error {
	if err := validID(id); err != nil {
		return err
	}
	if err := s.writeJSON(s.Path(SandboxesDir, id+sandboxCleanupSuffix), v); err != nil {
		return err
	}
	return s.syncSandboxCleanupDirectory()
}

// LoadSandboxCleanup reads the allocation from a cleanup marker.
func (s *Store) LoadSandboxCleanup(id string, v any) error {
	if err := validID(id); err != nil {
		return err
	}
	return s.readJSON(s.Path(SandboxesDir, id+sandboxCleanupSuffix), v)
}

// DeleteSandboxCleanup removes the marker after runtime Delete succeeds.
// Sync even if the marker is missing, in case a previous removal succeeded
// but its directory sync failed.
func (s *Store) DeleteSandboxCleanup(id string) error {
	if err := validID(id); err != nil {
		return err
	}
	if err := os.Remove(s.Path(SandboxesDir, id+sandboxCleanupSuffix)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.syncSandboxCleanupDirectory()
}

// LoadSandboxCleanups returns failed creates that still need runtime cleanup.
func (s *Store) LoadSandboxCleanups() ([]string, error) {
	entries, err := os.ReadDir(s.Path(SandboxesDir))
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		id, marker := strings.CutSuffix(entry.Name(), sandboxCleanupSuffix)
		// Only regular files with valid marker names belong to the inventory.
		// A conflicting directory can prevent a marker save while the live
		// record still needs startup reconciliation.
		if !marker || !entry.Type().IsRegular() || validID(id) != nil {
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// SnapshotDir returns the directory of one snapshot.
func (s *Store) SnapshotDir(id string) (string, error) {
	if err := validID(id); err != nil {
		return "", err
	}
	return s.Path(SnapshotsDir, id), nil
}

// SaveSnapshot writes the record of one snapshot.
func (s *Store) SaveSnapshot(id string, v any) error {
	return s.writeSnapshotRecord(id, snapshotRecord, v)
}

// StageSnapshot saves a snapshot record under a name that LoadSnapshots ignores.
func (s *Store) StageSnapshot(id string, v any) error {
	return s.writeSnapshotRecord(id, stagedSnapshot, v)
}

func (s *Store) writeSnapshotRecord(id, name string, v any) error {
	dir, err := s.SnapshotDir(id)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return s.writeJSON(filepath.Join(dir, name), v)
}

// PublishSnapshot installs the staged snapshot record under the loader's name.
// The caller serializes publication with the decision to discard the snapshot.
// A context that ends before the record is promoted, including during the
// Windows retry wait, returns the context error and leaves the record staged.
func (s *Store) PublishSnapshot(ctx context.Context, id string) error {
	dir, err := s.SnapshotDir(id)
	if err != nil {
		return err
	}
	return replaceSnapshotFile(ctx, filepath.Join(dir, stagedSnapshot), filepath.Join(dir, snapshotRecord))
}

// DiscardUnpublishedSnapshot removes a snapshot that never installed a ready
// record. There is no record removal to flush before deleting content, which
// lets cleanup proceed even after a failed flush of the snapshot directory.
func (s *Store) DiscardUnpublishedSnapshot(id string) error {
	dir, err := s.SnapshotDir(id)
	if err != nil {
		return err
	}
	return removeAll(dir)
}

// DeleteSnapshot deletes a snapshot with its content. It removes the
// published record first and flushes the snapshot directory, and only then
// deletes the rest of the tree. A removal that fails partway therefore never
// leaves a published record next to partly deleted content: the directory
// without a record is unusable, LoadSnapshots hands it to handleIncomplete at
// the next start, and a repeated DeleteSnapshot finishes the removal.
func (s *Store) DeleteSnapshot(id string) error {
	dir, err := s.SnapshotDir(id)
	if err != nil {
		return err
	}
	if err := removeFile(filepath.Join(dir, snapshotRecord)); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		// A missing record may mean that an earlier removal deleted it and
		// failed to flush the directory. Flush again before the content goes.
	}
	if err := s.syncSnapshotDirectory(dir); err != nil {
		return err
	}
	return removeAll(dir)
}

// transferArchivePattern matches the temporary archives that snapxfer creates
// in snapshots/ with CreateTemp: ".export-<id>-<digits>.tar" and
// ".import-<id>-<digits>.tar". Keep it in step with the prefixes in snapxfer.
// The first group captures the ID. isTransferArchive accepts the name only when
// the ID is a UUID v7, the form that the snapshot command validates, so a file
// that merely looks like a transfer archive stays in place.
var transferArchivePattern = regexp.MustCompile(`^\.(?:export|import)-(.+)-[0-9]+\.tar$`)

// isTransferArchive reports whether name is a transfer archive that snapxfer
// can generate: the export or import prefix, a UUID v7 snapshot ID and the
// numeric CreateTemp suffix.
func isTransferArchive(name string) bool {
	m := transferArchivePattern.FindStringSubmatch(name)
	return m != nil && uuidv7.Valid(m[1])
}

// LoadSnapshots decodes every snapshot record with decode. It passes
// directories with no published record to handleIncomplete for cleanup.
// It removes abandoned snapshot transfer archives, whose names carry a UUID v7
// snapshot ID, and leaves other files. A
// failed archive removal does not stop the load: it goes to handleArchiveError
// and the next start retries it. Failures to read or decode a published record
// still end the load, including a record entry that exists but cannot be
// followed, such as a dangling symbolic link: the snapshot directory stays.
func (s *Store) LoadSnapshots(decode func(data []byte) error, handleIncomplete func(path string), handleArchiveError func(path string, err error)) error {
	entries, err := os.ReadDir(s.Path(SnapshotsDir))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			if e.Type().IsRegular() && isTransferArchive(e.Name()) {
				path := s.Path(SnapshotsDir, e.Name())
				if err := removeFile(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					handleArchiveError(path, err)
				}
			}
			continue
		}
		dir := s.Path(SnapshotsDir, e.Name())
		record := filepath.Join(dir, snapshotRecord)
		data, err := os.ReadFile(record)
		if errors.Is(err, fs.ErrNotExist) {
			// ReadFile also reports ErrNotExist for an existing entry whose link
			// target is absent, such as a dangling symbolic link. Only an absent
			// entry marks an incomplete snapshot: cleanup would delete the
			// content of a snapshot whose record is merely unreadable.
			if _, statErr := os.Lstat(record); !errors.Is(statErr, fs.ErrNotExist) {
				if statErr == nil {
					statErr = err
				}
				return fmt.Errorf("store: read snapshot record %s: %w", e.Name(), statErr)
			}
			handleIncomplete(dir)
			continue
		}
		if err != nil {
			return fmt.Errorf("store: read snapshot record %s: %w", e.Name(), err)
		}
		if err := decode(data); err != nil {
			return fmt.Errorf("store: decode snapshot record %s: %w", e.Name(), err)
		}
	}
	return nil
}

// SaveExecs writes the exec records.
func (s *Store) SaveExecs(v any) error {
	return s.writeJSON(s.Path(ExecsFile), v)
}

// LoadExecs reads the exec records into v. A top-level JSON null is an error,
// like in LoadIdentity: it decodes into an empty slice, and the dispatcher
// would then replace the file and lose the replay protection.
func (s *Store) LoadExecs(v any) error {
	path := s.Path(ExecsFile)
	var raw json.RawMessage
	if err := s.readJSON(path, &raw); err != nil {
		return err
	}
	if string(raw) == "null" {
		return fmt.Errorf("store: decode %s: expected an exec record array, got null", ExecsFile)
	}
	return decodeJSON(path, raw, nil, v)
}

// Reset deletes local state, including the identity, under the enrollment
// lock. See ResetDir for the cleanup and error rules.
func (s *Store) Reset() error {
	return ResetDir(s.dir)
}
