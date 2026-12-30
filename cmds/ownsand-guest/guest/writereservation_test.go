// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func newInterruptedWrite(t *testing.T, h *harness) *ownsandv1.WriteFileRequest {
	t.Helper()
	target := filepath.Join(t.TempDir(), "target")
	releaseOnCleanup(t, h)
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: newID(t), Path: target, BindingSalt: make([]byte, 32), Data: []byte("new"),
	}
}

// interruptBeforeFirstChunk stops creation after the intent has the file identity
// and before apply saves the time of the first accepted chunk.
func interruptBeforeFirstChunk(t *testing.T, h *harness, req *ownsandv1.WriteFileRequest, expose bool) writeRecord {
	t.Helper()
	original := stageLink
	defer func() { stageLink = original }()
	stop := errors.New("simulated helper exit")
	var intent writeRecord
	stageLink = func(seed string, pinned *os.File, staging string) error {
		var err error
		intent, err = readWriteRecord(h.srv.writes.recordPath(req.GetWriteId()))
		if err != nil {
			t.Fatal(err)
		}
		if intent.Identity == nil || intent.Reservation.file() != seed || intent.TmpPath != staging {
			t.Fatal("creation intent does not describe the reserved file")
		}
		if expose {
			if err := os.Link(seed, staging); err != nil {
				t.Fatal(err)
			}
		}
		panic(stop)
	}
	func() {
		defer func() {
			if got := recover(); got != stop {
				t.Fatalf("expected to interrupt stage creation, got %v", got)
			}
		}()
		if _, err := h.srv.writes.apply(req); err != nil {
			t.Fatal(err)
		}
	}()
	return intent
}

func TestWriteRecoveryCreationIntent(t *testing.T) { //nolint:paralleltest // Replaces stageLink while interrupting initialization.
	for _, state := range []string{"intent only", "partial refresh", "no staging", "pre-existing", "replacement", "missing anchor"} {
		t.Run(state, func(t *testing.T) {
			h := newHarness(t, nil)
			req := newInterruptedWrite(t, h)
			intent := interruptBeforeFirstChunk(t, h, req, state != "no staging" && state != "pre-existing")
			stage, reserve := intent.TmpPath, intent.Reservation.Dir
			record := h.srv.writes.recordPath(req.GetWriteId())
			switch state {
			case "partial refresh":
				if err := os.WriteFile(record+".tmp", []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "replacement", "pre-existing":
				if state == "replacement" {
					if err := os.Remove(stage); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(stage, []byte("foreign"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "missing anchor":
				if err := os.Remove(intent.Reservation.file()); err != nil {
					t.Fatal(err)
				}
			}

			h = restart(t, h, nil)
			if state == "no staging" {
				if exists(t, reserve) || exists(t, record) {
					t.Fatal("startup kept the intent or reservation with no staging file")
				}
			} else {
				assertWriteLostAfterRestart(t, h, req)
				h.clock.Advance(14 * time.Minute)
				h.srv.Sweep()
				if !exists(t, stage) || !exists(t, record) {
					t.Fatal("sweep removed the staging file or intent before expiry")
				}
				h.clock.Advance(2 * time.Minute)
				h.srv.Sweep()
				switch state {
				case "pre-existing", "replacement":
					if got, err := os.ReadFile(stage); err != nil || string(got) != "foreign" {
						t.Fatalf("foreign file = %q, %v", got, err)
					}
				case "missing anchor":
					if !exists(t, stage) {
						t.Fatal("sweep removed a staging file without its ownership proof")
					}
				default:
					if exists(t, stage) {
						t.Fatal("sweep kept the owned staging file after expiry")
					}
				}
				if exists(t, reserve) || len(recordFiles(t, h)) != 0 {
					t.Fatal("sweep kept the reservation or record")
				}
			}
			if got, err := os.ReadFile(req.GetPath()); err != nil || string(got) != "old" {
				t.Fatalf("destination = %q, %v", got, err)
			}
		})
	}
}

func TestWriteRecoveryRetiresUnpublishedReservation(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	req := newInterruptedWrite(t, h)
	parent := h.srv.writes.reservationDir
	workspace, workspaceID, err := openWriteWorkspace(parent, true)
	if err != nil {
		t.Fatal(err)
	}
	workspace.Close()
	reserve := filepath.Join(parent, reservationPrefix+"fixture")
	if err := mkdirWriteReservation(reserve); err != nil {
		t.Fatal(err)
	}
	identity, err := identityOfPath(reserve)
	if err != nil {
		t.Fatal(err)
	}
	entry := &writeEntry{
		id: req.GetWriteId(), tmp: tempPath(req.GetPath(), req.GetWriteId()), lastChunk: h.clock.Now(),
		recordPath:  h.srv.writes.recordPath(req.GetWriteId()),
		reservation: &writeReservation{Dir: reserve, Identity: identity, Workspace: &workspaceID},
	}
	if err := saveWriteRecord(entry, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry.reservation.file(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry.tmp, []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	h = restart(t, h, nil)
	if exists(t, reserve) || len(recordFiles(t, h)) != 0 {
		t.Fatal("startup kept an unpublished reservation")
	}
	if got, err := os.ReadFile(entry.tmp); err != nil || string(got) != "foreign" {
		t.Fatalf("foreign file = %q, %v", got, err)
	}
}

func TestWriteRecoveryRejectsObsoleteRecordVersions(t *testing.T) {
	t.Parallel()
	for _, version := range []int{1, 2, 3} {
		h := newHarness(t, nil)
		req := newInterruptedWrite(t, h)
		stage := tempPath(req.GetPath(), req.GetWriteId())
		if err := os.WriteFile(stage, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		id, err := identityOfPath(stage)
		if err != nil {
			t.Fatal(err)
		}
		rec := writeRecord{Version: version, WriteID: req.GetWriteId(), TmpPath: stage, Identity: &id}
		now := h.clock.Now()
		if version == 1 {
			nano := now.UnixNano()
			rec.LastNano = &nano
		} else {
			seconds, nano := now.Unix(), now.Nanosecond()
			rec.LastSeconds, rec.LastNanosecond = &seconds, &nano
		}
		if version == 3 {
			rec.Reservation = &writeReservation{Dir: filepath.Join(filepath.Dir(stage), reservationPrefix+"old")}
		}
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(h.srv.writes.recordPath(req.GetWriteId()), data, 0o600); err != nil {
			t.Fatal(err)
		}
		h = restart(t, h, nil)
		if len(recordFiles(t, h)) != 0 {
			t.Fatalf("version %d record accepted at startup", version)
		}
		h.clock.Advance(OperationRetention)
		h.srv.Sweep()
		if data, err := os.ReadFile(stage); err != nil || string(data) != "partial" {
			t.Fatalf("version %d changed staging: %q, %v", version, data, err)
		}
	}
}

func TestWriteRecoveryFailedRefreshRetainsIntent(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	_, req := startPartialWrite(t, h)
	record := h.srv.writes.recordPath(req.GetWriteId())
	intent, err := readWriteRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(record+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Minute)
	chunk := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Offset: 7, Data: []byte("more")}
	if _, errd := h.write(chunk); errd != nil {
		t.Fatal(errd)
	}
	after, err := readWriteRecord(record)
	if err != nil || !after.lastChunk.Equal(intent.lastChunk) {
		t.Fatalf("failed refresh changed the durable intent: %v", err)
	}
	h = restart(t, h, nil)
	assertWriteLostAfterRestart(t, h, req)
	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	if exists(t, intent.TmpPath) || exists(t, intent.Reservation.Dir) || exists(t, record) {
		t.Fatal("sweep did not clean the write after a failed refresh")
	}
}

func TestWriteRecoveryCreationIntentRetriesStagingCleanup(t *testing.T) { //nolint:paralleltest // Replaces stageLink while interrupting initialization.
	h := newHarness(t, nil)
	req := newInterruptedWrite(t, h)
	intent := interruptBeforeFirstChunk(t, h, req, true)
	h = restart(t, h, nil)
	h.srv.writes.removeFile = func(path string) error {
		return &fs.PathError{Op: "remove", Path: path, Err: fs.ErrPermission}
	}
	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	if !exists(t, intent.TmpPath) || !exists(t, intent.Reservation.Dir) || len(recordFiles(t, h)) != 1 {
		t.Fatal("failed cleanup did not retain the staging file and proof")
	}
	if _, errd := h.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND ||
		!strings.Contains(errd.GetMessage(), "expired") {
		t.Fatalf("write while cleanup is pending: %v", errd)
	}
	h.srv.writes.removeFile = os.Remove
	h.srv.Sweep()
	if exists(t, intent.TmpPath) || exists(t, intent.Reservation.Dir) || len(recordFiles(t, h)) != 0 {
		t.Fatal("cleanup retry did not remove staging and recovery records")
	}
}

func TestWriteRecoveryDuringReservationAcquisition(t *testing.T) { //nolint:paralleltest // Replaces the reservation metadata lookup.
	for _, scenario := range []string{"metadata failure", "interrupted", "replaced workspace"} {
		t.Run(scenario, func(t *testing.T) {
			h := newHarness(t, nil)
			req := newInterruptedWrite(t, h)
			neighbor := filepath.Join(filepath.Dir(req.GetPath()), reservationPrefix+"unrelated")
			if err := os.Mkdir(neighbor, 0o700); err != nil {
				t.Fatal(err)
			}
			original := reservationIdentityOfFile
			defer func() { reservationIdentityOfFile = original }()
			stop := errors.New("simulated helper exit")
			var intent writeRecord
			reservationIdentityOfFile = func(*os.File) (fileIdentity, error) {
				var err error
				intent, err = readWriteRecord(h.srv.writes.recordPath(req.GetWriteId()))
				if err != nil {
					t.Fatal(err)
				}
				if intent.Reservation == nil || !intent.Reservation.Acquiring || intent.Identity != nil ||
					!exists(t, intent.Reservation.Dir) {
					t.Fatalf("want a durable intent for the new reservation: %+v", intent)
				}
				if scenario == "metadata failure" {
					return fileIdentity{}, errors.New("injected metadata error")
				}
				panic(stop)
			}
			if scenario == "metadata failure" {
				if _, errd := h.write(req); errd == nil {
					t.Fatal("initialization succeeded without the directory identity")
				}
			} else {
				func() {
					defer func() {
						if got := recover(); got != stop {
							t.Fatalf("expected interruption, got %v", got)
						}
					}()
					_, _ = h.srv.writes.apply(req)
				}()
			}
			reservationIdentityOfFile = original
			reservation := intent.Reservation.Dir
			if scenario == "replaced workspace" {
				workspace := filepath.Dir(reservation)
				moved := workspace + "-moved"
				if err := os.Rename(workspace, moved); err != nil {
					t.Fatal(err)
				}
				if err := mkdirWriteReservation(workspace); err != nil {
					t.Fatal(err)
				}
				if err := mkdirWriteReservation(reservation); err != nil {
					t.Fatal(err)
				}
			}
			h = restart(t, h, nil)
			if exists(t, reservation) != (scenario == "replaced workspace") || !exists(t, neighbor) {
				t.Fatal("recovery did not preserve the ownership boundary")
			}
			if exists(t, intent.TmpPath) || len(recordFiles(t, h)) != 0 {
				t.Fatal("recovery kept a staging name or obsolete intent")
			}
			if got, err := os.ReadFile(req.GetPath()); err != nil || string(got) != "old" {
				t.Fatalf("destination = %q, %v", got, err)
			}
			if _, errd := h.write(req); errd != nil {
				t.Fatal(errd)
			}
		})
	}
}

func TestWriteReservationOnDifferentVolume(t *testing.T) { //nolint:paralleltest // Replaces stageLink to simulate separate mounts.
	h := newHarness(t, nil)
	req := newInterruptedWrite(t, h)
	primary := h.srv.writes.reservationDir
	parent := filepath.Dir(req.GetPath())
	fallback := filepath.Join(parent, h.srv.writes.reservationName)
	original := stageLink
	defer func() { stageLink = original }()
	stageLink = func(seed string, pinned *os.File, staging string) error {
		if filepath.Dir(filepath.Dir(seed)) == primary {
			return writeVolumeMismatch
		}
		return original(seed, pinned, staging)
	}
	if _, errd := h.write(req); errd != nil {
		t.Fatal(errd)
	}
	intent, err := readWriteRecord(h.srv.writes.recordPath(req.GetWriteId()))
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Dir(intent.Reservation.Dir); got != fallback {
		t.Fatalf("reservation workspace = %q, want %q", got, fallback)
	}
	if items, err := os.ReadDir(primary); err != nil || len(items) != 0 {
		t.Fatalf("primary reservation was not removed: %v %v", items, err)
	}
	h = restart(t, h, nil)
	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	if exists(t, intent.Reservation.Dir) || exists(t, intent.TmpPath) || len(recordFiles(t, h)) != 0 {
		t.Fatal("recovery did not clean up the alternate volume's staging")
	}
	if items, err := os.ReadDir(fallback); err != nil || len(items) != 0 {
		t.Fatalf("expected an empty reusable workspace: %v %v", items, err)
	}
}

// A durable record save flushes the record directory after the rename: the
// flush must see the replacement content, not the record of the earlier
// refresh save. The refresh save skips the flush, and a flush failure fails
// the durable save.
func TestSaveWriteStateSyncsRecordDirectory(t *testing.T) { //nolint:paralleltest // Replaces syncRecordDirectory.
	original := syncRecordDirectory
	defer func() { syncRecordDirectory = original }()
	dir := t.TempDir()
	path := filepath.Join(dir, writeRecordName("w1"))
	var synced []string
	var contentAtSync []string
	syncRecordDirectory = func(d string) error {
		synced = append(synced, d)
		// The first save already left a record, so existence alone cannot tell
		// whether the flush ran before or after the replacement.
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		contentAtSync = append(contentAtSync, string(content))
		return nil
	}
	if err := saveWriteState(path, []byte(`{"a":1}`), false); err != nil {
		t.Fatal(err)
	}
	if len(synced) != 0 {
		t.Fatalf("refresh save synced %v; want no directory sync", synced)
	}
	if err := saveWriteState(path, []byte(`{"a":2}`), true); err != nil {
		t.Fatal(err)
	}
	if len(synced) != 1 || synced[0] != dir || len(contentAtSync) != 1 || contentAtSync[0] != `{"a":2}` {
		t.Fatalf("durable save synced %v (record content at sync %q); want %q after the replacement with %q", synced, contentAtSync, dir, `{"a":2}`)
	}
	syncRecordDirectory = func(string) error { return errors.New("injected directory sync failure") }
	if err := saveWriteState(path, []byte(`{"a":3}`), true); err == nil {
		t.Fatal("durable save ignored a directory sync failure")
	}
}

// The creation intent reaches stable storage before staging is exposed, and a
// directory sync failure blocks the staging link and cleans up.
func TestWriteIntentDirectorySyncBeforeStaging(t *testing.T) { //nolint:paralleltest // Replaces syncRecordDirectory and stageLink.
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "failure"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			req := newInterruptedWrite(t, h)
			recordDir := filepath.Dir(h.srv.writes.recordPath(req.GetWriteId()))
			originalSync, originalLink := syncRecordDirectory, stageLink
			defer func() { syncRecordDirectory, stageLink = originalSync, originalLink }()
			syncs, linked := 0, 0
			syncRecordDirectory = func(d string) error {
				if d != recordDir {
					t.Errorf("synced %q; want the record directory %q", d, recordDir)
				}
				syncs++
				if fail {
					return errors.New("injected directory sync failure")
				}
				return originalSync(d)
			}
			stageLink = func(seed string, pinned *os.File, staging string) error {
				// Three durable saves (intent, directory identity, file
				// identity) precede the staging link.
				if syncs != 3 {
					t.Errorf("directory syncs before staging = %d; want 3", syncs)
				}
				linked++
				return originalLink(seed, pinned, staging)
			}
			_, err := h.srv.writes.apply(req)
			if fail {
				if err == nil || linked != 0 {
					t.Fatalf("apply = %v with %d staging links; want a failure before staging", err, linked)
				}
				if exists(t, tempPath(req.GetPath(), req.GetWriteId())) {
					t.Fatal("staging file exists after failed intent save")
				}
				if got, readErr := os.ReadFile(req.GetPath()); readErr != nil || string(got) != "old" {
					t.Fatalf("target after failed intent save = %q, %v; want it unchanged", got, readErr)
				}
				if files := recordFiles(t, h); len(files) != 0 {
					t.Fatalf("records after failed intent save: %v; want the canonical record removed", files)
				}
				if _, ok := h.srv.writes.entries[req.GetWriteId()]; ok {
					t.Fatal("entry stays registered after the record was removed")
				}
				// The first request retries once the directory sync recovers.
				fail, syncs, linked = false, 0, 0
				if _, err := h.srv.writes.apply(req); err != nil || linked != 1 {
					t.Fatalf("retry = %v with %d staging links; want success", err, linked)
				}
				return
			}
			if err != nil || linked != 1 {
				t.Fatalf("apply = %v with %d staging links; want success", err, linked)
			}
		})
	}
}

// If the canonical record of a failed first intent save cannot be removed, a
// record-only entry stays registered and a later sweep removes the record.
func TestWriteIntentDirectorySyncFailureKeepsCleanupWhenRecordRemovalFails(t *testing.T) { //nolint:paralleltest // Replaces syncRecordDirectory, removeRecordFile and stageLink.
	h := newHarness(t, nil)
	req := newInterruptedWrite(t, h)
	id := req.GetWriteId()
	recordPath := h.srv.writes.recordPath(id)
	originalSync, originalRemove, originalLink := syncRecordDirectory, removeRecordFile, stageLink
	defer func() { syncRecordDirectory, removeRecordFile, stageLink = originalSync, originalRemove, originalLink }()
	syncRecordDirectory = func(string) error { return errors.New("injected directory sync failure") }
	blockRemoval := true
	removalAttempts := 0
	removeRecordFile = func(name string) error {
		if name == recordPath {
			removalAttempts++
			if blockRemoval {
				return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrPermission}
			}
		}
		return originalRemove(name)
	}
	stageLink = func(string, *os.File, string) error {
		t.Error("staging link created after failed intent save")
		return nil
	}

	_, err := h.srv.writes.apply(req)
	// The caller gets the directory sync failure, not the cleanup failure.
	var opErr *opError
	if !errors.As(err, &opErr) || opErr.code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("apply = %v; want the file system error of the directory sync", err)
	}
	if removalAttempts != 1 {
		t.Fatalf("record removal attempts = %d; want 1", removalAttempts)
	}
	e, ok := h.srv.writes.entries[id]
	if !ok || !e.gone || !e.recordOnly {
		t.Fatalf("pending cleanup entry registered = %t; want a gone record-only entry", ok)
	}
	if !exists(t, recordPath) {
		t.Fatal("record missing while its removal is blocked")
	}
	if exists(t, tempPath(req.GetPath(), id)) {
		t.Fatal("staging file exists after failed intent save")
	}
	if got, readErr := os.ReadFile(req.GetPath()); readErr != nil || string(got) != "old" {
		t.Fatalf("target after failed intent save = %q, %v; want it unchanged", got, readErr)
	}

	h.srv.Sweep()
	if removalAttempts != 2 || !exists(t, recordPath) {
		t.Fatalf("sweep with removal blocked: attempts=%d, record present=%t", removalAttempts, exists(t, recordPath))
	}
	blockRemoval = false
	h.srv.Sweep()
	if files := recordFiles(t, h); len(files) != 0 {
		t.Fatalf("records after the sweep: %v; want none", files)
	}
	if _, ok := h.srv.writes.entries[id]; ok {
		t.Fatal("cleanup entry remains after the record was removed")
	}
}

// An inspection error that proves nothing about the workspace, such as a
// transient EACCES, must keep the acquisition intent so that a later sweep
// can remove the reserved name. Only verified absence or rejection retires it.
func TestWriteRecoveryKeepsAcquisitionIntentOnInspectionError(t *testing.T) { //nolint:paralleltest // Replaces the workspace lookup and the reservation metadata lookup.
	h := newHarness(t, nil)
	req := newInterruptedWrite(t, h)
	originalIdentity := reservationIdentityOfFile
	defer func() { reservationIdentityOfFile = originalIdentity }()
	stop := errors.New("simulated helper exit")
	var intent writeRecord
	reservationIdentityOfFile = func(*os.File) (fileIdentity, error) {
		var err error
		intent, err = readWriteRecord(h.srv.writes.recordPath(req.GetWriteId()))
		if err != nil {
			t.Fatal(err)
		}
		panic(stop)
	}
	func() {
		defer func() {
			if got := recover(); got != stop {
				t.Fatalf("expected interruption, got %v", got)
			}
		}()
		_, _ = h.srv.writes.apply(req)
	}()
	reservationIdentityOfFile = originalIdentity
	if intent.Reservation == nil || !intent.Reservation.Acquiring {
		t.Fatalf("want an acquisition intent: %+v", intent)
	}
	reservation := intent.Reservation.Dir

	originalLstat := lstatWriteWorkspace
	defer func() { lstatWriteWorkspace = originalLstat }()
	lstatWriteWorkspace = func(path string) (fs.FileInfo, error) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: syscall.EACCES}
	}
	h = restart(t, h, nil)
	if !exists(t, reservation) || len(recordFiles(t, h)) != 1 {
		t.Fatal("an inconclusive inspection discarded the acquisition intent")
	}

	lstatWriteWorkspace = originalLstat
	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	if exists(t, reservation) || len(recordFiles(t, h)) != 0 {
		t.Fatal("the retry did not remove the reserved name and the intent")
	}
}
