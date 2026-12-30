// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const (
	createdTracked = "tracked.txt"
	createdNew     = "new.txt"
	createdLog     = "build.log"
)

// createdFixture is a synced Linux workspace with a baseline file and a
// guest-only file, plus a local file that a failed sync can create.
type createdFixture struct {
	c      *Client
	srv    *sandruntest.Server
	ds     *sandrunv1.DevSession
	ws     string
	dir    string
	params SyncParams
	before manifest
}

func newCreatedFixture(t *testing.T) *createdFixture {
	t.Helper()
	return newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
}

// newCreatedFixtureFor creates the fixture for a guest OS. The fake guest runs
// the POSIX scripts on the host filesystem for every guest OS but Windows.
func newCreatedFixtureFor(t *testing.T, osys sandrunv1.GuestOs) *createdFixture {
	t.Helper()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, osys)
	f := &createdFixture{c: c, srv: srv, ds: ds, ws: ds.GetWorkspacePath()}
	f.dir = newRepo(t, map[string]string{createdTracked: "alpha"}, nil, "")
	f.params = SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: f.dir}
	if _, err := c.Sync(t.Context(), f.params); err != nil {
		t.Fatal(err)
	}
	f.before = guestManifest(t, ds)
	if err := os.WriteFile(filepath.Join(f.ws, createdLog), []byte("guest output"), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *createdFixture) setLocal(t *testing.T, rel, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, rel), []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *createdFixture) removeLocal(t *testing.T, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(f.dir, rel)); err != nil {
		t.Fatal(err)
	}
}

// failManifestWrite makes the write that follows the next apply command fail.
// The inspect command carries no guestEnvWorkspace, so it never arms the fault.
func (f *createdFixture) failManifestWrite() {
	f.srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if env[guestEnvWorkspace] == f.ws && env[guestEnvLock] == "" {
			f.srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
		}
	}
}

// failApply replaces the apply command with one that fails before it changes
// the workspace. The returned function restores the command; the test cleanup
// calls it too.
func failApply(t *testing.T) (restore func()) {
	t.Helper()
	saved := posixScripts[opApply]
	posixScripts[opApply] = "exit 1"
	restore = func() { posixScripts[opApply] = saved }
	t.Cleanup(restore)
	return restore
}

// freshClient returns a client without state from earlier syncs.
func (f *createdFixture) freshClient(t *testing.T) *Client {
	t.Helper()
	c, err := New(Options{BaseURL: f.srv.URL, APIKey: f.srv.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f *createdFixture) requireFailedSync(t *testing.T, c *Client, code connect.Code) {
	t.Helper()
	res, err := c.Sync(t.Context(), f.params)
	if res != nil || connect.CodeOf(err) != code {
		t.Fatalf("failed sync = %+v, %v, want code %v", res, err, code)
	}
	f.srv.BeforeExec = nil
	if got := guestManifest(t, f.ds); !maps.Equal(got.Files, f.before.Files) {
		t.Fatalf("manifest after failed sync = %+v, want %+v", got.Files, f.before.Files)
	}
}

func (f *createdFixture) record(t *testing.T) createdRecord {
	t.Helper()
	body, err := os.ReadFile(f.ws + createdFilesSuffix)
	if errors.Is(err, os.ErrNotExist) {
		return createdRecord{}
	}
	if err != nil {
		t.Fatal(err)
	}
	record, err := parseCreatedRecord(body, sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func (f *createdFixture) requireGuestFile(t *testing.T, rel, want string) {
	t.Helper()
	if got := readGuest(t, f.ds, rel); got != want {
		t.Fatalf("guest %s = %q, want %q", rel, got, want)
	}
}

func (f *createdFixture) requireGuestAbsent(t *testing.T, rel string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(f.ws, rel)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("guest %s: stat error = %v, want not exist", rel, err)
	}
}

// requireNoRecoveryData checks that publication and cleanup removed the lock,
// the pending list, the created-file record and every temporary input.
func (f *createdFixture) requireNoRecoveryData(t *testing.T) {
	t.Helper()
	if matches := artifactsBeside(t, f.ws, ".sandrun-sync-"); len(matches) != 0 {
		t.Fatalf("recovery data left: %v", matches)
	}
	if _, err := os.Lstat(f.ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock stat error = %v, want not exist", err)
	}
}

// requireNoWork checks that an unchanged sync uploads and deletes nothing and
// writes nothing to the guest.
func (f *createdFixture) requireNoWork(t *testing.T, c *Client) {
	t.Helper()
	writes, execs := f.srv.Calls(writeProc), f.srv.Calls(execProc)
	res, err := c.Sync(t.Context(), f.params)
	if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.BytesSent != 0 || len(res.Warnings) != 0 {
		t.Fatalf("unchanged sync = %+v, %v", res, err)
	}
	if got := f.srv.Calls(writeProc) - writes; got != 0 {
		t.Fatalf("unchanged sync made %d writes", got)
	}
	if got := f.srv.Calls(execProc) - execs; got != 2 {
		t.Fatalf("unchanged sync ran %d guest commands, want lock and cleanup", got)
	}
}

func digestOf(contents string) string {
	sum := sha256.Sum256([]byte(contents))
	return hex.EncodeToString(sum[:])
}

func TestSyncRemovesFileCreatedBeforeFailedManifestWrite(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	f.setLocal(t, createdNew, "created by the failed sync")
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
	f.requireGuestFile(t, createdNew, "created by the failed sync")
	if got := f.record(t); !got.owns(createdNew, digestOf("created by the failed sync")) || len(got) != 1 {
		t.Fatalf("record after failed sync = %v", got)
	}

	f.removeLocal(t, createdNew)
	retry := f.freshClient(t)
	res, err := retry.Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 1 || res.Uploaded != 0 || len(res.Warnings) != 0 {
		t.Fatalf("retry = %+v, %v, want one deletion", res, err)
	}
	f.requireGuestAbsent(t, createdNew)
	f.requireGuestFile(t, createdLog, "guest output")
	f.requireGuestFile(t, createdTracked, "alpha")
	if got := guestManifest(t, f.ds); !maps.Equal(got.Files, f.before.Files) {
		t.Fatalf("manifest after retry = %+v, want %+v", got.Files, f.before.Files)
	}
	f.requireNoRecoveryData(t)
	f.requireNoWork(t, retry)
}

func TestSyncKeepsGuestFilesWithoutSyncOwnership(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	t.Run("failed apply created nothing", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.setLocal(t, createdNew, "from the failed sync")
		restore := failApply(t)
		f.requireFailedSync(t, f.c, connect.CodeInternal)
		f.requireGuestAbsent(t, createdNew)
		if got := f.record(t); !got.owns(createdNew, digestOf("from the failed sync")) {
			t.Fatalf("record after failed apply = %v", got)
		}
		if err := os.WriteFile(filepath.Join(f.ws, createdNew), []byte("guest-only data"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.removeLocal(t, createdNew)
		restore()
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 || res.Uploaded != 0 {
			t.Fatalf("retry = %+v, %v", res, err)
		}
		f.requireGuestFile(t, createdNew, "guest-only data")
		f.requireGuestFile(t, createdLog, "guest output")
		f.requireNoRecoveryData(t)
	})

	t.Run("guest replaced the created file", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.setLocal(t, createdNew, "created by the failed sync")
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
		f.requireGuestFile(t, createdNew, "created by the failed sync")
		if err := os.WriteFile(filepath.Join(f.ws, createdNew), []byte("guest replacement"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.removeLocal(t, createdNew)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 || res.Uploaded != 0 {
			t.Fatalf("retry = %+v, %v", res, err)
		}
		f.requireGuestFile(t, createdNew, "guest replacement")
		f.requireNoRecoveryData(t)
	})

	t.Run("guest replaced the created file with a link", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.setLocal(t, createdNew, "created by the failed sync")
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
		if err := os.Remove(filepath.Join(f.ws, createdNew)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(createdLog, filepath.Join(f.ws, createdNew)); err != nil {
			t.Fatal(err)
		}
		f.removeLocal(t, createdNew)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 {
			t.Fatalf("retry = %+v, %v", res, err)
		}
		if target, err := os.Readlink(filepath.Join(f.ws, createdNew)); err != nil || target != createdLog {
			t.Fatalf("guest link = %q, %v", target, err)
		}
		f.requireGuestFile(t, createdLog, "guest output")
	})

	t.Run("path existed before the sync", func(t *testing.T) {
		f := newCreatedFixture(t)
		if err := os.WriteFile(filepath.Join(f.ws, createdNew), []byte("guest-only data"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.setLocal(t, createdNew, "overwrites the guest file")
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
		f.requireGuestFile(t, createdNew, "overwrites the guest file")
		if got := f.record(t); len(got) != 0 {
			t.Fatalf("record for a path the guest already held = %v", got)
		}
		f.removeLocal(t, createdNew)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 {
			t.Fatalf("retry = %+v, %v", res, err)
		}
		f.requireGuestFile(t, createdNew, "overwrites the guest file")
	})
}

func TestSyncKeepsSelectedFileCreatedBeforeFailedManifestWrite(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	f.setLocal(t, createdNew, "first")
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

	// The local file changes and stays selected, so the retry uploads it again.
	f.setLocal(t, createdNew, "second")
	retry := f.freshClient(t)
	res, err := retry.Sync(t.Context(), f.params)
	if err != nil || res.Uploaded != 1 || res.Deleted != 0 {
		t.Fatalf("retry = %+v, %v", res, err)
	}
	f.requireGuestFile(t, createdNew, "second")
	if got := guestManifest(t, f.ds).Files[createdNew]; got.SHA256 != digestOf("second") {
		t.Fatalf("manifest entry = %+v", got)
	}
	f.requireNoRecoveryData(t)
	f.requireNoWork(t, retry)

	// After publication the manifest owns the path, so deletion is ordinary.
	f.removeLocal(t, createdNew)
	res, err = retry.Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 1 || res.Uploaded != 0 {
		t.Fatalf("deletion sync = %+v, %v", res, err)
	}
	f.requireGuestAbsent(t, createdNew)
	f.requireGuestFile(t, createdLog, "guest output")
	f.requireNoRecoveryData(t)
}

func TestSyncTracksChangedContentOfFileCreatedBeforeFailedManifestWrite(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	f.setLocal(t, createdNew, "first")
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

	// The retry overwrites the created file with new content and fails again.
	f.setLocal(t, createdNew, "second")
	f.failManifestWrite()
	f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
	f.requireGuestFile(t, createdNew, "second")
	if got := f.record(t); !got.owns(createdNew, digestOf("first")) || !got.owns(createdNew, digestOf("second")) {
		t.Fatalf("record after second failure = %v", got)
	}

	f.removeLocal(t, createdNew)
	res, err := f.freshClient(t).Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 1 {
		t.Fatalf("retry = %+v, %v", res, err)
	}
	f.requireGuestAbsent(t, createdNew)
	f.requireNoRecoveryData(t)
}

func TestSyncCreatedRecordSurvivesSecondPublicationFailure(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	f.setLocal(t, createdNew, "created by the failed sync")
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

	f.removeLocal(t, createdNew)
	f.failManifestWrite()
	f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
	f.requireGuestAbsent(t, createdNew)
	if got := f.record(t); !got.owns(createdNew, digestOf("created by the failed sync")) {
		t.Fatalf("record after second failure = %v", got)
	}

	// The file is gone, so the last retry has nothing left to delete.
	retry := f.freshClient(t)
	res, err := retry.Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 0 || res.Uploaded != 0 {
		t.Fatalf("last retry = %+v, %v", res, err)
	}
	f.requireGuestFile(t, createdLog, "guest output")
	f.requireNoRecoveryData(t)
	f.requireNoWork(t, retry)
}

func TestSyncRepeatsRecoveryAfterSecondPublicationFailure(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	f.setLocal(t, createdNew, "created by the failed sync")
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

	// The guest file is back before the last retry, as after a guest restore
	// of the same content; the record still proves the content.
	f.removeLocal(t, createdNew)
	f.failManifestWrite()
	f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
	f.requireGuestAbsent(t, createdNew)
	if err := os.WriteFile(filepath.Join(f.ws, createdNew), []byte("created by the failed sync"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := f.freshClient(t).Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 1 {
		t.Fatalf("last retry = %+v, %v", res, err)
	}
	f.requireGuestAbsent(t, createdNew)
	f.requireNoRecoveryData(t)
}

func TestSyncStopsBeforeApplyWhenCreatedRecordCannotBeWritten(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	f.setLocal(t, createdNew, "must not reach the guest")
	f.srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		// The inspect command runs before the SDK saves the record.
		if req.GetEnv()[guestEnvInspectWorkspace] == f.ws {
			f.srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("record write denied")))
		}
	}
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
	f.requireGuestAbsent(t, createdNew)
	f.requireGuestFile(t, createdLog, "guest output")
	f.requireNoRecoveryData(t)

	// Without the fault, the same sync publishes the file.
	res, err := f.c.Sync(t.Context(), f.params)
	if err != nil || res.Uploaded != 1 {
		t.Fatalf("sync after the fault = %+v, %v", res, err)
	}
	f.requireGuestFile(t, createdNew, "must not reach the guest")
}

func TestSyncCreatedRecordAfterWorkspaceRecovery(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	if err := os.RemoveAll(f.ws); err != nil {
		t.Fatal(err)
	}
	f.setLocal(t, createdNew, "created in a recreated workspace")
	f.failManifestWrite()
	res, err := f.c.Sync(t.Context(), f.params)
	f.srv.BeforeExec = nil
	if res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("failed sync = %+v, %v", res, err)
	}
	record := f.record(t)
	for _, rel := range []string{createdTracked, createdNew} {
		if len(record[rel]) != 1 {
			t.Fatalf("record omits %s after workspace recovery: %v", rel, record)
		}
	}

	f.removeLocal(t, createdNew)
	retry := f.freshClient(t)
	res, err = retry.Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 1 {
		t.Fatalf("retry = %+v, %v", res, err)
	}
	f.requireGuestAbsent(t, createdNew)
	f.requireGuestFile(t, createdTracked, "alpha")
	f.requireNoRecoveryData(t)
}

func TestSyncRejectsInvalidCreatedRecord(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	if err := os.WriteFile(f.ws+createdFilesSuffix, []byte("new.txt\x00not-a-digest\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.setLocal(t, createdNew, "must not reach the guest")
	res, err := f.c.Sync(t.Context(), f.params)
	if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	f.requireGuestAbsent(t, createdNew)
	if _, err := os.Lstat(f.ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock stat error = %v, want not exist", err)
	}
}

func TestSyncWithoutCreatedRecordKeepsLegacyBehavior(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	// A workspace from an earlier SDK has a manifest and no record.
	f.requireNoRecoveryData(t)
	f.setLocal(t, createdNew, "added")
	res, err := f.c.Sync(t.Context(), f.params)
	if err != nil || res.Uploaded != 1 || res.Deleted != 0 {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	f.removeLocal(t, createdNew)
	res, err = f.c.Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 1 {
		t.Fatalf("deletion = %+v, %v", res, err)
	}
	f.requireGuestFile(t, createdLog, "guest output")
	f.requireNoRecoveryData(t)
}

func TestCreatedRecordEncoding(t *testing.T) {
	t.Parallel()
	a, b := digestOf("a"), digestOf("b")
	record := createdRecord{}
	record.add("dir/new.txt", b)
	record.add("dir/new.txt", a)
	record.add("another", a)
	record.add("dir/ünïcode-ファイル.txt", a)
	got, err := parseCreatedRecord(record.encode(), sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err != nil || !maps.EqualFunc(record, got, func(x, y map[string]struct{}) bool { return maps.Equal(x, y) }) {
		t.Fatalf("round trip = %v, %v", got, err)
	}
	if got, err := parseCreatedRecord(nil, sandrunv1.GuestOs_GUEST_OS_LINUX); err != nil || len(got) != 0 {
		t.Fatalf("empty record = %v, %v", got, err)
	}
	for name, body := range map[string]string{
		"missing terminator": "a\x00" + a,
		"odd fields":         "a\x00" + a + "\x00b\x00",
		"bad digest":         "a\x00" + "ABC" + "\x00",
		"upper case digest":  "a\x00" + string([]byte{'A'}) + a[1:] + "\x00",
		"absolute path":      "/a\x00" + a + "\x00",
		"parent path":        "../a\x00" + a + "\x00",
		"empty path":         "\x00" + a + "\x00",
		"invalid UTF-8 path": "dir/\xff.txt\x00" + a + "\x00",
		"truncated UTF-8":    "dir/\xe3\x83.txt\x00" + a + "\x00",
	} {
		if _, err := parseCreatedRecord([]byte(body), sandrunv1.GuestOs_GUEST_OS_LINUX); !errors.Is(err, errInvalidCreatedRecord) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
	if !record.extends(createdRecord{}) || record.extends(record.clone()) {
		t.Error("extends must report only entries that the other record lacks")
	}
	if got := record.size(); got != int64(len(record.encode())) {
		t.Errorf("size = %d, encoded %d", got, len(record.encode()))
	}
}

func TestParseCreatedRecordRejectsManySeparatorsWithoutAllocatingThem(t *testing.T) { //nolint:paralleltest // Not parallel: measures process-wide TotalAlloc.
	body := bytes.Repeat([]byte{0}, 1<<20)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := parseCreatedRecord(body, sandrunv1.GuestOs_GUEST_OS_LINUX)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, errInvalidCreatedRecord) {
		t.Fatalf("parseCreatedRecord error = %v, want invalid record", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 1<<20 {
		t.Fatalf("parseCreatedRecord allocated %d bytes for an invalid record with many separators, want less than 1 MiB", allocated)
	}
}

func TestParseCreatedRecordRejectsMissingDigestBeforeAllocatingEntries(t *testing.T) { //nolint:paralleltest // Not parallel: measures process-wide TotalAlloc.
	const entries = 12_000
	digest := strings.Repeat("a", sha256HexLength)
	var input bytes.Buffer
	for i := range entries {
		input.WriteString("path-")
		input.WriteString(strconv.Itoa(i))
		input.WriteByte(0)
		input.WriteString(digest)
		input.WriteByte(0)
	}
	input.WriteString("missing-digest\x00")

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := parseCreatedRecord(input.Bytes(), sandrunv1.GuestOs_GUEST_OS_LINUX)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, errInvalidCreatedRecord) {
		t.Fatalf("parseCreatedRecord error = %v, want invalid record", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 512<<10 {
		t.Fatalf("parseCreatedRecord allocated %d bytes before rejecting a missing digest, want less than 512 KiB", allocated)
	}
}

func TestInspectResultLineCountDoesNotAllocateForSeparators(t *testing.T) { //nolint:paralleltest // AllocsPerRun requires a non-parallel test.
	result := strings.Repeat("\n", 1<<20)
	want := 1 << 20
	var got int
	if allocations := testing.AllocsPerRun(10, func() { got = inspectResultLineCount(result) }); allocations != 0 {
		t.Fatalf("inspectResultLineCount allocated %.2f times for separator-heavy output", allocations)
	}
	if got != want {
		t.Fatalf("inspectResultLineCount = %d, want %d", got, want)
	}
}

// inspectHashTool names the hash utility that a TestInspectScriptStates run
// puts on the inspect command's PATH.
type inspectHashTool int

const (
	inspectSha256sum inspectHashTool = iota
	inspectShasum
	inspectNoHashTool
)

// TestInspectScriptStates runs the POSIX inspect command in a temporary
// workspace and checks each state it reports. The command runs with a PATH
// that holds only sh, xargs and a fixture hash utility, so the result does not
// depend on the hash utilities of the host.
func TestInspectScriptStates(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	ws := t.TempDir()
	write := func(rel, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(ws, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, rel), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("plain.txt", "plain")
	write("dir/nested.txt", "nested")
	write("odd name -n\n.txt", "odd")
	write("real/inside.txt", "inside")
	if err := os.Symlink("real", filepath.Join(ws, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("plain.txt", filepath.Join(ws, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(ws, "dangling")); err != nil {
		t.Fatal(err)
	}
	entries := []string{
		"hplain.txt", "eplain.txt", "hdir/nested.txt", "hdir", "emissing.txt", "hmissing/child.txt",
		"hlink.txt", "hdangling", "hlinked/inside.txt", "elinked/inside.txt", "hodd name -n\n.txt", "hplain.txt/child",
	}
	hashed := func(plain, nested, odd string) []string {
		return []string{
			plain, "file", nested, "other", "absent", "absent",
			"other", "other", "other", "other", odd, "absent",
		}
	}
	for _, tc := range []struct {
		name string
		tool inspectHashTool
		want []string
	}{
		{"sha256sum", inspectSha256sum, hashed("file "+digestOf("plain"), "file "+digestOf("nested"), "file "+digestOf("odd"))},
		{"shasum", inspectShasum, hashed("file "+digestOf("plain"), "file "+digestOf("nested"), "file "+digestOf("odd"))},
		{"no hash utility", inspectNoHashTool, hashed("unverified", "unverified", "unverified")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := runInspectScript(t, ws, entries, tc.tool); !slices.Equal(got, tc.want) {
				t.Fatalf("inspect results:\n got %q\nwant %q", got, tc.want)
			}
			if got := runInspectScript(t, ws, nil, tc.tool); len(got) != 0 {
				t.Fatalf("empty list reported %q", got)
			}
		})
	}
}

// inspectPathDir returns a directory that holds only sh, xargs, ls and, as tool
// selects, a fixture sha256sum or shasum. The fixture is a shell script that
// uses no external command and knows the digests of the three file contents
// that TestInspectScriptStates hashes.
func inspectPathDir(t *testing.T, tool inspectHashTool) string {
	t.Helper()
	dir := t.TempDir()
	var sh string
	for _, name := range []string{"sh", "xargs", "ls"} {
		target, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("the inspect command needs %s: %v", name, err)
		}
		if name == "sh" {
			sh = target
		}
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	name := map[inspectHashTool]string{inspectSha256sum: "sha256sum", inspectShasum: "shasum"}[tool]
	if name == "" {
		return dir
	}
	var script strings.Builder
	script.WriteString("#!" + sh + "\nIFS= read -r c || :\ncase $c in\n")
	for _, contents := range []string{"plain", "nested", "odd"} {
		script.WriteString(contents + ") printf '%s  -\\n' " + digestOf(contents) + " ;;\n")
	}
	script.WriteString("*) exit 1 ;;\nesac\n")
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runInspectScript(t *testing.T, ws string, entries []string, tool inspectHashTool) []string {
	t.Helper()
	scratch := t.TempDir()
	list, result := filepath.Join(scratch, "list"), filepath.Join(scratch, "result")
	if err := os.WriteFile(list, pathList(entries, false), 0o644); err != nil {
		t.Fatal(err)
	}
	args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_LINUX, opInspect)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
	cmd.Env = append(os.Environ(),
		"PATH="+inspectPathDir(t, tool),
		guestEnvInspectWorkspace+"="+ws, guestEnvInspectList+"="+list, guestEnvInspectResult+"="+result)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("inspect command: %v\n%s", err, out)
	}
	body, err := os.ReadFile(result)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
}

// TestSyncKeepsCreatedFileAtOrBelowSkippedRoot checks that recovery of a file
// from a failed sync leaves a path alone once it becomes a nested repository
// root, and a path below that root, while a similarly named sibling stays
// eligible for normal recovery. A case-insensitive guest also leaves a
// differently spelled path alone, and a Linux guest keeps spellings distinct.
// The fake guest keeps the created file at its exact path on every host.
func TestSyncKeepsCreatedFileAtOrBelowSkippedRoot(t *testing.T) {
	t.Parallel()
	const linux, macos = sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS
	for _, tc := range []struct {
		name string
		osys sandrunv1.GuestOs
		// skipped is the path that becomes a nested repository.
		skipped string
		// created is the path that the failed sync created.
		created string
		// wantDeleted and wantGuest are the deletions and the guest file after the retry.
		wantDeleted int
		wantGuest   bool
	}{
		{name: "exact root", osys: linux, skipped: createdNew, created: createdNew, wantDeleted: 0, wantGuest: true},
		{name: "below root", osys: linux, skipped: "sub", created: "sub/new.txt", wantDeleted: 0, wantGuest: true},
		{name: "similarly named sibling", osys: linux, skipped: "sub", created: "sub-other.txt", wantDeleted: 1, wantGuest: false},
		{name: "sibling directory", osys: linux, skipped: "sub", created: "sub-other/new.txt", wantDeleted: 1, wantGuest: false},
		{name: "case alias of the root on macOS", osys: macos, skipped: "Sub", created: "sub", wantDeleted: 0, wantGuest: true},
		{name: "below a case alias on macOS", osys: macos, skipped: "Sub", created: "sub/new.txt", wantDeleted: 0, wantGuest: true},
		{name: "sibling of a case alias on macOS", osys: macos, skipped: "Sub", created: "sub-other/new.txt", wantDeleted: 1, wantGuest: false},
		{name: "below a case alias on Linux", osys: linux, skipped: "Sub", created: "sub/new.txt", wantDeleted: 1, wantGuest: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCreatedFixtureFor(t, tc.osys)
			if dir := pathDir(tc.created); dir != "" {
				if err := os.MkdirAll(filepath.Join(f.dir, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			f.setLocal(t, tc.created, "created by the failed sync")
			f.failManifestWrite()
			f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
			f.requireGuestFile(t, tc.created, "created by the failed sync")

			// The local file goes away and tc.skipped becomes a nested
			// repository, which sync skips.
			if err := os.RemoveAll(filepath.Join(f.dir, tc.created)); err != nil {
				t.Fatal(err)
			}
			if dir := pathDir(tc.created); dir != "" {
				if err := os.RemoveAll(filepath.Join(f.dir, dir)); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Join(f.dir, tc.skipped), 0o755); err != nil {
				t.Fatal(err)
			}
			git(t, f.dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(f.dir, tc.skipped))

			retry := f.freshClient(t)
			res, err := retry.Sync(t.Context(), f.params)
			if err != nil || res.Deleted != tc.wantDeleted || !slices.Equal(res.Submodules, []string{tc.skipped}) {
				t.Fatalf("retry = %+v, %v, want %d deletions and skipped %q", res, err, tc.wantDeleted, tc.skipped)
			}
			if tc.wantGuest {
				f.requireGuestFile(t, tc.created, "created by the failed sync")
			} else {
				f.requireGuestAbsent(t, tc.created)
			}
			f.requireGuestFile(t, createdLog, "guest output")
		})
	}
}

// TestSyncAbandonedReplacementDirectoryKeepsGuestEdits covers a directory that
// replaces a file which only a failed sync created. The manifest does not track
// the file, so the child sits in the pending list and in the created-file
// record. When the local tree drops the directory again, the digest decides
// whether the sync owns the child: the pending list alone does not.
func TestSyncAbandonedReplacementDirectoryKeepsGuestEdits(t *testing.T) {
	t.Parallel()
	const (
		dir   = "made"
		child = "made/child.txt"
	)
	setup := func(t *testing.T) *createdFixture {
		t.Helper()
		f := newCreatedFixture(t)
		f.setLocal(t, dir, "file created by the first failed sync")
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
		if err := os.Remove(filepath.Join(f.dir, dir)); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(f.dir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		f.setLocal(t, child, "created by the second failed sync")
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
		f.requireGuestFile(t, child, "created by the second failed sync")
		if got := f.record(t); !got.owns(child, digestOf("created by the second failed sync")) {
			t.Fatalf("record after the second failed sync = %v", got)
		}
		checkPendingUpdates(t, f.ws, dir, child)
		if err := os.RemoveAll(filepath.Join(f.dir, dir)); err != nil {
			t.Fatal(err)
		}
		return f
	}

	t.Run("guest edited the child", func(t *testing.T) {
		f := setup(t)
		if err := os.WriteFile(filepath.Join(f.ws, filepath.FromSlash(child)), []byte("guest edit"), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 || res.Uploaded != 0 {
			t.Fatalf("retry = %+v, %v, want no deletion", res, err)
		}
		f.requireGuestFile(t, child, "guest edit")
		f.requireGuestFile(t, createdLog, "guest output")
		f.requireGuestFile(t, createdTracked, "alpha")
		if got := guestManifest(t, f.ds); !maps.Equal(got.Files, f.before.Files) {
			t.Fatalf("manifest after retry = %+v, want %+v", got.Files, f.before.Files)
		}
		f.requireNoRecoveryData(t)
	})

	t.Run("child is unmodified", func(t *testing.T) {
		f := setup(t)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Uploaded != 0 || res.Deleted != 0 || len(res.Warnings) != 0 {
			t.Fatalf("retry = %+v, %v", res, err)
		}
		f.requireGuestAbsent(t, child)
		f.requireGuestAbsent(t, dir)
		f.requireGuestFile(t, createdLog, "guest output")
		if got := guestManifest(t, f.ds); !maps.Equal(got.Files, f.before.Files) {
			t.Fatalf("manifest after retry = %+v, want %+v", got.Files, f.before.Files)
		}
		f.requireNoRecoveryData(t)
	})
}
