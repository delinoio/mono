// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// verifyDelay is the wait between an export and its first R2 listing.
const verifyDelay = 15 * time.Minute
const verifyPoll = 30 * time.Second

// exportVerifyFixture is an exported snapshot of the fake agent: two parts of
// 1 MiB under the prefix of its attempt.
type exportVerifyFixture struct {
	env    *testenv.Env
	org    *testenv.Org
	snapID string
	ticks  chan<- time.Time
	// prefix is the attempt prefix; part1 and part2 are the keys of its parts.
	prefix, part1, part2 string
	// exportedAt is the clock reading at the end of the export.
	exportedAt time.Time
}

func newExportVerifyFixture(t *testing.T, options ...testenv.Option) *exportVerifyFixture {
	t.Helper()
	ticks := make(chan time.Time)
	env := testenv.New(t, append(options, func(opts *app.Options) {
		opts.ExportVerifyTicks = ticks
		opts.Timing.ExportVerifyPoll = 0 // Use the default retry interval.
	})...)
	org := env.NewOrg("alice")
	setupAgent(t, env, org, nil)
	exportedAt := env.Clock.Now()
	snapID := exportedSnapshot(t, org)
	command, _ := exportColumns(t, env, snapID)
	prefix := attemptPrefixOf(org.ID, snapID, command)
	return &exportVerifyFixture{env: env, org: org, snapID: snapID, ticks: ticks, prefix: prefix, part1: prefix + "1", part2: prefix + "2", exportedAt: exportedAt}
}

// verification returns the export state and the verification columns.
func (f *exportVerifyFixture) verification(t *testing.T) (state ownsandv1.SnapshotExportState, verified bool, after *time.Time) {
	t.Helper()
	var export int16
	if err := f.env.DB.Pool.QueryRow(context.Background(), "SELECT export_state, export_verified, export_verify_after FROM snapshots WHERE snapshot_id = $1", f.snapID).
		Scan(&export, &verified, &after); err != nil {
		t.Fatal(err)
	}
	return ownsandv1.SnapshotExportState(export), verified, after
}

type exportManifestPart struct {
	PartNumber int32
	SizeBytes  int64
	SHA256     []byte
}

func (f *exportVerifyFixture) manifest(t *testing.T) []exportManifestPart {
	t.Helper()
	rows, err := f.env.DB.Pool.Query(context.Background(),
		"SELECT part_number, size_bytes, sha256 FROM snapshot_parts WHERE snapshot_id = $1 ORDER BY part_number", f.snapID)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[exportManifestPart])
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

// run advances the clock by d and makes one verifier pass.
func (f *exportVerifyFixture) run(d time.Duration) {
	f.env.Clock.Advance(d)
	f.env.App.Control.RunExportVerifyOnce(context.Background())
}

func (f *exportVerifyFixture) wantExported(t *testing.T, verified bool) {
	t.Helper()
	if state, got, _ := f.verification(t); state != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED || got != verified {
		t.Fatalf("export state %v, verified %v; want EXPORTED, verified %v", state, got, verified)
	}
}

// wantLog asserts that the logs carry every part. One part is a plain substring
// lookup over the whole log. Several parts must all match the same log record,
// so fragments of different records cannot satisfy one assertion together.
func (f *exportVerifyFixture) wantLog(t *testing.T, parts ...string) {
	t.Helper()
	logs := f.env.Logs.String()
	if len(parts) == 1 {
		if !strings.Contains(logs, parts[0]) {
			t.Fatalf("logs lack %s", parts[0])
		}
		return
	}
	for line := range strings.SplitSeq(logs, "\n") {
		if logRecordHasParts(line, parts) {
			return
		}
	}
	t.Fatalf("no single log record has all of %s in logs:\n%s", strings.Join(parts, ", "), logs)
}

// logRecordHasParts reports whether one JSON log line carries every part. A part
// written as a key/value fragment such as `"reason":"x"` must equal the
// top-level field of the decoded record, so a nested value or a longer value
// cannot match it. Any other part is a substring of the line.
func logRecordHasParts(line string, parts []string) bool {
	var record map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		record = nil
	}
	for _, part := range parts {
		var field map[string]json.RawMessage
		if err := json.Unmarshal([]byte("{"+part+"}"), &field); err != nil || len(field) != 1 {
			if !strings.Contains(line, part) {
				return false
			}
			continue
		}
		for key, want := range field {
			got, ok := record[key]
			if !ok || !jsonEqual(got, want) {
				return false
			}
		}
	}
	return true
}

// jsonEqual reports whether two JSON values are equal after compaction.
func jsonEqual(a, b json.RawMessage) bool {
	var ca, cb bytes.Buffer
	if json.Compact(&ca, a) != nil || json.Compact(&cb, b) != nil {
		return false
	}
	return bytes.Equal(ca.Bytes(), cb.Bytes())
}

// TestLogRecordHasParts checks the one-record log matcher without a database.
func TestLogRecordHasParts(t *testing.T) {
	t.Parallel()
	record := `{"time":"2026-01-01T00:00:00Z","level":"WARN","msg":"export_verification_failed","reason":"missing_part","snapshot_id":"s1","parts":2}`
	other := `{"level":"INFO","msg":"export_verified","snapshot_id":"s1"}`
	tests := []struct {
		name  string
		line  string
		parts []string
		want  bool
	}{
		{"all fields on one record", record, []string{`"msg":"export_verification_failed"`, `"reason":"missing_part"`, `"snapshot_id":"s1"`}, true},
		{"number field", record, []string{`"msg":"export_verification_failed"`, `"parts":2`}, true},
		{"reason on another record", other, []string{`"msg":"export_verified"`, `"reason":"missing_part"`}, false},
		{"msg on another record", record, []string{`"msg":"export_verified"`, `"reason":"missing_part"`}, false},
		{"value prefix is not equal", record, []string{`"reason":"missing"`}, false},
		{"single fragment", record, []string{`"reason":"missing_part"`}, true},
		{"plain text part is a substring", `{"msg":"x","error":"test: removal commit rejected"}`, []string{`"msg":"x"`, "removal commit rejected"}, true},
		{"line that is not JSON", `plain "msg":"x" "reason":"y"`, []string{`"msg":"x"`, `"reason":"y"`}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := logRecordHasParts(tc.line, tc.parts); got != tc.want {
				t.Fatalf("logRecordHasParts(%q, %q) = %v, want %v", tc.line, tc.parts, got, tc.want)
			}
		})
	}
	// Split-record input: no single line has both fragments.
	logs := record + "\n" + other + "\n"
	parts := []string{`"msg":"export_verified"`, `"reason":"missing_part"`}
	for line := range strings.SplitSeq(logs, "\n") {
		if logRecordHasParts(line, parts) {
			t.Fatalf("split-record logs matched on line %q", line)
		}
	}
}

func (f *exportVerifyFixture) wantLogCount(t *testing.T, event string, want int, fields ...string) {
	t.Helper()
	count := 0
	for line := range strings.SplitSeq(f.env.Logs.String(), "\n") {
		if !strings.Contains(line, `"msg":"`+event+`"`) {
			continue
		}
		count++
		for _, field := range fields {
			if !strings.Contains(line, field) {
				t.Errorf("%s event lacks %s: %s", event, field, line)
			}
		}
	}
	if count != want {
		t.Errorf("%s event count = %d, want %d", event, count, want)
	}
}

// wantFailed checks that the verification failed the export for reason: the
// snapshot is EXPORT_FAILED, its manifest is gone and a clean-up job covers
// the attempt prefix.
func (f *exportVerifyFixture) wantFailed(t *testing.T, reason, key string) {
	t.Helper()
	if state, _, _ := f.verification(t); state != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED {
		t.Fatalf("export state = %v, want EXPORT_FAILED", state)
	}
	if got := len(manifestHashes(t, f.env, f.snapID)); got != 0 {
		t.Fatalf("manifest has %d parts after the failure, want none", got)
	}
	if _, ok := cleanupJobs(t, f.env)[f.prefix]; !ok {
		t.Fatalf("no clean-up job for %s: %v", f.prefix, cleanupJobs(t, f.env))
	}
	f.wantLog(t, `"msg":"export_verification_failed"`, `"reason":"`+reason+`"`, `"object_key":"`+key+`"`, `"snapshot_id":"`+f.snapID+`"`)
}

func TestExportVerifierControlledTick(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	f.env.Clock.Advance(verifyDelay)
	f.wantExported(t, false)
	if got := f.env.Objects.ListCalls(); got != 0 {
		t.Fatalf("list calls before tick = %d, want 0", got)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	select {
	case f.ticks <- f.env.Clock.Now():
	case <-ctx.Done():
		t.Fatal("export verifier did not receive the tick")
	}

	waitLog(t, f.env, `"msg":"export_verified"`)
	f.wantExported(t, true)
	if got := f.env.Objects.ListCalls(); got != 1 {
		t.Fatalf("list calls after tick = %d, want 1", got)
	}
}

// TestExportVerificationPassesMatchingParts checks that the export becomes
// verified once, never lists R2 before export_verify_after and never lists a
// verified row again, even when an object is replaced later.
func TestExportVerificationPassesMatchingParts(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	if state, verified, after := f.verification(t); state != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED || verified || after == nil || !after.Equal(f.exportedAt.Add(verifyDelay)) {
		t.Fatalf("after the export: state %v, verified %v, verify_after %v; want EXPORTED, unverified, %v", state, verified, after, f.exportedAt.Add(verifyDelay))
	}
	// Too early: one second before export_verify_after nothing is listed.
	f.run(verifyDelay - time.Second)
	if got := f.env.Objects.ListCalls(); got != 0 {
		t.Fatalf("listed %d times before export_verify_after", got)
	}
	f.wantExported(t, false)

	f.run(time.Second)
	f.wantExported(t, true)
	if got := f.env.Objects.ListCalls(); got != 1 {
		t.Fatalf("list calls = %d, want 1", got)
	}
	f.wantLog(t, `"msg":"export_verified"`, `"snapshot_id":"`+f.snapID+`"`)

	// A verified row is never listed again, so a later replacement changes
	// nothing.
	f.env.Objects.PutSized(f.part1, 9<<20)
	f.run(time.Hour)
	f.wantExported(t, true)
	if got := f.env.Objects.ListCalls(); got != 1 {
		t.Fatalf("list calls = %d after verification, want 1", got)
	}
	if got := len(manifestHashes(t, f.env, f.snapID)); got != 2 {
		t.Fatalf("manifest has %d parts, want 2", got)
	}
}

func TestLegacySnapshotExport(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		legacy  bool
		missing bool
	}{
		{name: "retained", legacy: true},
		{name: "retained with missing part", legacy: true, missing: true},
		{name: "current attempt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			objects := map[string]string{}
			s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.URL.Path == "/bucket" && r.URL.Query().Get("list-type") == "2" {
					prefix := r.URL.Query().Get("prefix")
					fmt.Fprint(w, "<ListBucketResult>")
					for key, data := range objects {
						if strings.HasPrefix(key, prefix) {
							fmt.Fprintf(w, "<Contents><Key>%s</Key><Size>%d</Size></Contents>", key, len(data))
						}
					}
					fmt.Fprint(w, "</ListBucketResult>")
					return
				}
				key := strings.TrimPrefix(r.URL.Path, "/bucket/")
				data, ok := objects[key]
				if r.Method == http.MethodGet && ok && r.URL.Query().Get("X-Amz-Signature") != "" {
					fmt.Fprint(w, data)
					return
				}
				http.NotFound(w, r)
			}))
			t.Cleanup(s3.Close)
			f := newExportVerifyFixture(t, func(o *app.Options) {
				o.Objects = &objectstore.R2{
					Endpoint: s3.URL, Bucket: "bucket", AccessKeyID: "fixture", SecretAccessKey: "test",
					Client: s3.Client(), Now: o.Now,
				}
			})
			ctx := t.Context()
			initialManifest := f.manifest(t)
			if tc.legacy {
				// Migration 0004 kept command IDs NULL for already exported snapshots.
				if _, err := f.env.DB.Pool.Exec(ctx, `UPDATE snapshots SET export_command_id = NULL,
					export_channel_id = NULL, export_verify_after = NULL WHERE snapshot_id = $1`, f.snapID); err != nil {
					t.Fatal(err)
				}
				f.prefix = "organizations/" + f.org.ID + "/snapshots/" + f.snapID + "/parts/"
				f.run(0)
				f.wantExported(t, false)
			}
			// The fixture serves the bytes that the fake agent hashed at export.
			bodies := []string{string(testenv.ExportPartBody(1)), string(testenv.ExportPartBody(2))}
			mu.Lock()
			objects[f.prefix+"1"] = bodies[0]
			if !tc.missing {
				objects[f.prefix+"2"] = bodies[1]
			}
			// Objects from a sibling attempt must be outside the listing.
			objects[attemptPrefixOf(f.org.ID, f.snapID, "other-attempt")+"1"] = "unrelated"
			mu.Unlock()

			f.run(verifyDelay)
			if tc.missing {
				f.wantFailed(t, "missing_part", f.prefix+"2")
				if jobs := cleanupJobs(t, f.env); len(jobs) != 1 {
					t.Fatalf("clean-up jobs = %v, want only %s", jobs, f.prefix)
				}
				return
			}
			f.wantExported(t, true)
			if got := f.manifest(t); !reflect.DeepEqual(got, initialManifest) {
				t.Fatal("verification changed the part manifest")
			}
			if jobs := cleanupJobs(t, f.env); len(jobs) != 0 {
				t.Fatalf("verification started clean-up jobs: %v", jobs)
			}

			device, agent := setupAgent(t, f.env, f.org, nil)
			importCommandID := withholdImportResult(agent)
			created, err := f.org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(f.org.ID, f.snapID, device.ID)))
			if err != nil {
				t.Fatal(err)
			}
			commandID := importCommandID()
			importParts := agent.WaitFor("import command", func(e *ownsandv1.AgentEnvelope) bool {
				return e.GetCommand().GetCommandId() == commandID
			}).GetCommand().GetImportSnapshot().GetParts()
			grant := requestDownloadURLs(agent, f.snapID, "read-export")
			if grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
				t.Fatal("expected a successful grant with two download URLs")
			}
			downloaded := make([][]byte, 0, len(grant.GetPartUrls()))
			for i, part := range grant.GetPartUrls() {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, part.GetUrl(), nil)
				if err != nil {
					t.Fatalf("invalid download URL for part %d", part.GetPartNumber())
				}
				if want := "/bucket/" + f.prefix + fmt.Sprint(i+1); req.URL.Path != want {
					t.Fatalf("download path = %s, want %s", req.URL.Path, want)
				}
				resp, err := s3.Client().Do(req)
				if err != nil {
					t.Fatalf("download request failed for part %d", part.GetPartNumber())
				}
				data, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK || err != nil || string(data) != bodies[i] {
					t.Fatalf("download of part %d returned status %d and %d bytes, read error: %v", part.GetPartNumber(), resp.StatusCode, len(data), err)
				}
				downloaded = append(downloaded, data)
			}
			// The agent never trusts the hashes in R2, so the downloaded bytes
			// must match the digests that the control plane dispatched.
			if err := checkPartDigests(importParts, downloaded); err != nil {
				t.Fatal(err)
			}
			sendImportResult(agent, commandID)
			waitState(t, f.org.OwnerClient, f.org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		})
	}
}

// checkPartDigests checks that the downloaded bytes of every part hash to the
// digest of the same part in the manifest that an ImportSnapshot command
// carries, and that the manifest covers exactly the downloaded parts. It
// stands in for the digest check of the real agent.
func checkPartDigests(manifest []*ownsandv1.SnapshotPart, downloaded [][]byte) error {
	if len(manifest) != len(downloaded) {
		return fmt.Errorf("import manifest has %d parts, downloaded %d", len(manifest), len(downloaded))
	}
	for i, part := range manifest {
		if want := int32(i + 1); part.GetPartNumber() != want {
			return fmt.Errorf("import manifest part %d has part number %d", want, part.GetPartNumber())
		}
		if got := sha256.Sum256(downloaded[i]); !bytes.Equal(got[:], part.GetSha256()) {
			return fmt.Errorf("sha256 of downloaded part %d is %x, import manifest has %x", part.GetPartNumber(), got, part.GetSha256())
		}
	}
	return nil
}

// TestCheckPartDigestsDetectsTamperedBody is the mutation check of the export
// round trip: a served body that changed without its manifest entry, a
// manifest entry that changed without its body and a manifest that lacks a
// part must each fail the digest check.
func TestCheckPartDigestsDetectsTamperedBody(t *testing.T) {
	t.Parallel()
	manifest := func() []*ownsandv1.SnapshotPart {
		return []*ownsandv1.SnapshotPart{
			{PartNumber: 1, SizeBytes: testenv.ExportPartSize, Sha256: testenv.ExportPartDigest(1)},
			{PartNumber: 2, SizeBytes: testenv.ExportPartSize, Sha256: testenv.ExportPartDigest(2)},
		}
	}
	bodies := func() [][]byte { return [][]byte{testenv.ExportPartBody(1), testenv.ExportPartBody(2)} }

	if err := checkPartDigests(manifest(), bodies()); err != nil {
		t.Fatalf("matching bodies failed the digest check: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(manifest []*ownsandv1.SnapshotPart, bodies [][]byte) ([]*ownsandv1.SnapshotPart, [][]byte)
	}{
		{"served body changed", func(m []*ownsandv1.SnapshotPart, b [][]byte) ([]*ownsandv1.SnapshotPart, [][]byte) {
			b[1][0] ^= 1
			return m, b
		}},
		{"manifest digest changed", func(m []*ownsandv1.SnapshotPart, b [][]byte) ([]*ownsandv1.SnapshotPart, [][]byte) {
			m[0].Sha256 = testenv.ExportPartDigest(2)
			return m, b
		}},
		{"digest of the signed URL", func(m []*ownsandv1.SnapshotPart, b [][]byte) ([]*ownsandv1.SnapshotPart, [][]byte) {
			sum := sha256.Sum256([]byte("memory://PUT/part-1"))
			m[0].Sha256 = sum[:]
			return m, b
		}},
		{"missing manifest part", func(m []*ownsandv1.SnapshotPart, b [][]byte) ([]*ownsandv1.SnapshotPart, [][]byte) {
			return m[:1], b
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, b := tc.mutate(manifest(), bodies())
			if err := checkPartDigests(m, b); err == nil {
				t.Fatal("the digest check passed for a mutated fixture")
			}
		})
	}
}

// TestExportVerificationFailsMismatchingParts checks that a size difference,
// an unlisted object and a missing part each fail the export, delete the
// manifest, start the attempt prefix clean-up and allow a new export.
func TestExportVerificationFailsMismatchingParts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		reason string
		part   string
		tamper func(f *exportVerifyFixture)
	}{
		{"size difference", "size_mismatch", "2", func(f *exportVerifyFixture) { f.env.Objects.PutSized(f.part2, 1<<20+1) }},
		{"late replacement", "size_mismatch", "1", func(f *exportVerifyFixture) { f.env.Objects.PutObject(f.part1, make([]byte, 7)) }},
		{"unlisted object", "unlisted_object", "3", func(f *exportVerifyFixture) { f.env.Objects.PutSized(f.prefix+"3", 1) }},
		{"missing part", "missing_part", "2", func(f *exportVerifyFixture) { f.env.Objects.RemoveObject(f.part2) }},
		{"wrong size then missing part", "missing_part", "2", func(f *exportVerifyFixture) {
			f.env.Objects.PutSized(f.part1, 7)
			f.env.Objects.RemoveObject(f.part2)
		}},
		{"missing part then wrong size", "missing_part", "1", func(f *exportVerifyFixture) {
			f.env.Objects.RemoveObject(f.part1)
			f.env.Objects.PutSized(f.part2, 7)
		}},
		{"wrong size and unlisted object", "size_mismatch", "1", func(f *exportVerifyFixture) {
			f.env.Objects.PutSized(f.part1, 7)
			f.env.Objects.PutSized(f.prefix+"3", 1)
		}},
		{"missing part and unlisted object", "missing_part", "2", func(f *exportVerifyFixture) {
			f.env.Objects.RemoveObject(f.part2)
			f.env.Objects.PutSized(f.prefix+"3", 1)
		}},
		{"two missing parts", "missing_part", "1", func(f *exportVerifyFixture) {
			f.env.Objects.RemoveObject(f.part1)
			f.env.Objects.RemoveObject(f.part2)
		}},
		{"two size differences", "size_mismatch", "1", func(f *exportVerifyFixture) {
			f.env.Objects.PutSized(f.part1, 7)
			f.env.Objects.PutSized(f.part2, 7)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExportVerifyFixture(t)
			tc.tamper(f)
			f.run(verifyDelay)
			f.wantFailed(t, tc.reason, f.prefix+tc.part)

			// The clean-up job deletes the attempt prefix, and a new export
			// starts a new verification.
			f.env.App.Control.RunCleanupOnce(context.Background())
			if got := f.env.Objects.DeletedPrefixes(); len(got) != 1 || got[0] != f.prefix {
				t.Fatalf("clean-up sweeps = %v, want %s", got, f.prefix)
			}
			if got := exportSnapshotRPC(t, f.org.OwnerClient, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
				t.Fatalf("retry state = %v", got)
			}
			waitExportState(t, f.org.OwnerClient, f.org.ID, f.snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)
			f.wantExported(t, false)
			if _, _, after := f.verification(t); after == nil || !after.Equal(f.env.Clock.Now().Add(verifyDelay)) {
				t.Fatalf("current writer's retry deadline = %v, want %v", after, f.env.Clock.Now().Add(verifyDelay))
			}
			f.run(verifyDelay)
			f.wantExported(t, true)
		})
	}
}

// TestExportVerificationRetriesAfterR2Failure checks that an R2 listing error
// preserves the export and that a later pass verifies it.
func TestExportVerificationRetriesAfterR2Failure(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	f.env.Objects.SetListFail(errors.New("r2 is down"))
	f.run(verifyDelay)
	f.wantExported(t, false)
	if got := len(manifestHashes(t, f.env, f.snapID)); got != 2 {
		t.Fatalf("manifest has %d parts after an R2 failure, want 2", got)
	}
	if got := len(cleanupJobs(t, f.env)); got != 0 {
		t.Fatalf("%d clean-up jobs after an R2 failure, want none", got)
	}
	f.wantLog(t, `"msg":"export_verification_retry"`, `"reason":"r2_list_failed"`)

	f.env.Objects.SetListFail(nil)
	f.run(verifyPoll - time.Second)
	f.wantExported(t, false)
	if got := f.env.Objects.ListCalls(); got != 1 {
		t.Fatalf("list calls before retry = %d, want 1", got)
	}
	f.run(time.Second)
	f.wantExported(t, true)
}

// TestExportVerificationWithoutObjectStore checks that a control plane
// without R2 changes nothing.
func TestExportVerificationWithoutObjectStore(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	manifest := f.manifest(t)
	if len(manifest) != 2 {
		t.Fatalf("initial manifest has %d parts, want 2", len(manifest))
	}
	_, _, deadline := f.verification(t)
	if want := f.exportedAt.Add(verifyDelay); deadline == nil || !deadline.Equal(want) {
		t.Fatalf("initial verification deadline = %v, want %v", deadline, want)
	}
	if got := len(cleanupJobs(t, f.env)); got != 0 {
		t.Fatalf("initial cleanup queue has %d jobs, want none", got)
	}

	f.env.App.Service.Objects = nil
	for i, delay := range []time.Duration{verifyDelay, time.Hour} {
		f.run(delay)
		state, verified, after := f.verification(t)
		if state != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED || verified {
			t.Fatalf("pass %d: export state %v, verified %v; want EXPORTED, unverified", i+1, state, verified)
		}
		if after == nil || !after.Equal(*deadline) {
			t.Fatalf("pass %d: verification deadline = %v, want %v", i+1, after, deadline)
		}
		if got := f.manifest(t); !slices.EqualFunc(got, manifest, func(a, b exportManifestPart) bool {
			return a.PartNumber == b.PartNumber && a.SizeBytes == b.SizeBytes && bytes.Equal(a.SHA256, b.SHA256)
		}) {
			t.Fatalf("pass %d: manifest = %+v, want %+v", i+1, got, manifest)
		}
		if jobs := cleanupJobs(t, f.env); len(jobs) != 0 {
			t.Fatalf("pass %d: cleanup queue = %v, want empty", i+1, jobs)
		}
	}
	f.wantLog(t, `"msg":"export_verification_retry"`, `"reason":"r2_not_configured"`)
}

// TestExportVerificationSchedulesRowsWithoutTime checks that a row without
// export_verify_after (exported before the migration, or by a release that
// does not set it) is first scheduled for the upload URL lifetime after it is
// seen, and verified only then.
func TestExportVerificationSchedulesRowsWithoutTime(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	if _, err := f.env.DB.Pool.Exec(context.Background(), "UPDATE snapshots SET export_verified = false, export_verify_after = NULL WHERE snapshot_id = $1", f.snapID); err != nil {
		t.Fatal(err)
	}
	// Long after the export, the first sight only schedules the row.
	f.run(24 * time.Hour)
	if got := f.env.Objects.ListCalls(); got != 0 {
		t.Fatalf("listed %d times at the first sight of the row", got)
	}
	seen := f.env.Clock.Now()
	if _, verified, after := f.verification(t); verified || after == nil || !after.Equal(seen.Add(verifyDelay)) {
		t.Fatalf("verified %v, verify_after %v; want unverified and %v", verified, after, seen.Add(verifyDelay))
	}
	f.run(verifyDelay - time.Second)
	if got := f.env.Objects.ListCalls(); got != 0 {
		t.Fatalf("listed %d times before the scheduled time", got)
	}
	f.run(time.Second)
	f.wantExported(t, true)
	if got := f.env.Objects.ListCalls(); got != 1 {
		t.Fatalf("list calls = %d, want 1", got)
	}
}

// These statements use the previous release's snapshot column list. In
// particular, the claim and completion do not write verification metadata.
const legacySnapshotColumns = `snapshot_id::text, organization_id::text, source_sandbox_id::text, COALESCE(device_id::text, ''), state, export_state,
	guest_os, host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode, has_memory_state, size_bytes, COALESCE(macos_hardware_model, ''::bytea),
	COALESCE(machine_lineage::text, ''), created_by_kind, created_by_id, create_time,
	COALESCE(export_command_id::text, ''), COALESCE(export_channel_id::text, '')`

func claimLegacyExport(t *testing.T, database *db.DB, snapshotID, commandID, channelID string) {
	t.Helper()
	rows, err := database.Pool.Query(t.Context(), `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5
		WHERE snapshot_id = $1 RETURNING `+legacySnapshotColumns,
		snapshotID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING), int64(64<<20), commandID, channelID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pgx.CollectExactlyOneRow(rows, pgx.RowToMap); err != nil {
		t.Fatalf("claim legacy export: %v", err)
	}
}

func completeLegacyExport(t *testing.T, database *db.DB, snapshotID string, part exportManifestPart) {
	t.Helper()
	err := database.InTx(t.Context(), func(tx pgx.Tx) error {
		ctx := t.Context()
		if _, err := tx.Exec(ctx, "DELETE FROM snapshot_parts WHERE snapshot_id = $1", snapshotID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO snapshot_parts (snapshot_id, part_number, size_bytes, sha256) VALUES ($1, $2, $3, $4)",
			snapshotID, part.PartNumber, part.SizeBytes, part.SHA256); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1",
			snapshotID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED))
		return err
	})
	if err != nil {
		t.Fatalf("complete legacy export: %v", err)
	}
}

func TestExportVerificationWaitsForLegacyRetry(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	firstCommand, channel := exportColumns(t, f.env, f.snapID)
	f.env.Objects.RemoveObject(f.part2)
	f.run(verifyDelay)
	f.wantFailed(t, "missing_part", f.part2)
	failedAt := f.env.Clock.Now()
	if _, verified, after := f.verification(t); verified || after == nil || !after.Equal(failedAt.Add(verifyPoll)) {
		t.Fatalf("failed attempt: verified %v, deadline %v, want false and %v", verified, after, failedAt.Add(verifyPoll))
	}

	f.env.Clock.Advance(time.Minute)
	const retryCommand = "018f0000-0000-7000-8000-000000000019"
	retryPrefix := attemptPrefixOf(f.org.ID, f.snapID, retryCommand)
	retryPart := exportManifestPart{PartNumber: 1, SizeBytes: 23, SHA256: bytes.Repeat([]byte{1}, 32)}
	claimLegacyExport(t, f.env.DB, f.snapID, retryCommand, channel)
	completeLegacyExport(t, f.env.DB, f.snapID, retryPart)
	f.env.Objects.PutSized(retryPrefix+"1", retryPart.SizeBytes)

	firstSeen := failedAt.Add(2 * time.Minute)
	deadline := firstSeen.Add(verifyDelay)
	for _, advance := range []time.Duration{time.Minute, verifyDelay - time.Second} {
		f.run(advance)
		f.wantExported(t, false)
		if _, _, after := f.verification(t); after == nil || !after.Equal(deadline) {
			t.Fatalf("retry deadline = %v, want %v", after, deadline)
		}
		if got := f.env.Objects.ListCalls(); got != 1 {
			t.Fatalf("list calls before retry deadline = %d, want only the failed attempt's call", got)
		}
	}
	f.run(time.Second)
	f.wantExported(t, true)
	f.run(verifyPoll)
	if got := f.env.Objects.ListCalls(); got != 2 {
		t.Fatalf("list calls = %d, want one for each attempt", got)
	}
	f.wantLogCount(t, "export_verification_failed", 1, `"command_id":"`+firstCommand+`"`)
	f.wantLogCount(t, "export_verified", 1, `"command_id":"`+retryCommand+`"`)
	if command, _ := exportColumns(t, f.env, f.snapID); command != retryCommand {
		t.Fatalf("export command = %s, want %s", command, retryCommand)
	}
	if parts := f.manifest(t); len(parts) != 1 || parts[0].PartNumber != retryPart.PartNumber ||
		parts[0].SizeBytes != retryPart.SizeBytes || !bytes.Equal(parts[0].SHA256, retryPart.SHA256) {
		t.Fatalf("retry manifest = %+v, want %+v", parts, retryPart)
	}
	if jobs := cleanupJobs(t, f.env); len(jobs) != 1 || jobs[f.prefix].IsZero() {
		t.Fatalf("cleanup jobs = %v, want only the failed attempt's prefix %s", jobs, f.prefix)
	}
}

func TestExportVerificationAttemptMigrationRearmsPendingRows(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	database, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 18))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)

	const orgID = "018f0000-0000-7000-8000-000000000001"
	const exportedID = "018f0000-0000-7000-8000-000000000002"
	const exportingID = "018f0000-0000-7000-8000-000000000003"
	const verifiedID = "018f0000-0000-7000-8000-000000000004"
	const newID = "018f0000-0000-7000-8000-000000000005"
	const commandID = "018f0000-0000-7000-8000-000000000006"
	const channelID = "018f0000-0000-7000-8000-000000000007"
	const exported = ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED
	const exporting = ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING
	const notExported = ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_NOT_EXPORTED
	clock := testenv.NewClock()
	staleDeadline := clock.Now().Add(-time.Minute)
	part := exportManifestPart{PartNumber: 1, SizeBytes: 23, SHA256: bytes.Repeat([]byte{1}, 32)}
	if _, err := database.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", orgID, clock.Now()); err != nil {
		t.Fatal(err)
	}
	insertLegacySnapshot := func(snapshotID string) {
		t.Helper()
		rows, err := database.Pool.Query(ctx, `INSERT INTO snapshots (snapshot_id, organization_id, source_sandbox_id, device_id, state, export_state,
			guest_os, host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode, machine_lineage, created_by_kind, created_by_id, create_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17) RETURNING `+legacySnapshotColumns,
			snapshotID, orgID, snapshotID, nil, int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_READY), int16(notExported),
			int16(1), int16(1), int16(1), 1, int64(512), int64(8), int16(1), nil, int16(1), "test", clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pgx.CollectExactlyOneRow(rows, pgx.RowToMap); err != nil {
			t.Fatalf("insert legacy snapshot: %v", err)
		}
	}
	for _, id := range []string{exportedID, exportingID, verifiedID} {
		insertLegacySnapshot(id)
		claimLegacyExport(t, database, id, commandID, channelID)
		if id != exportingID {
			completeLegacyExport(t, database, id, part)
		}
		if _, err := database.Pool.Exec(ctx, "UPDATE snapshots SET export_verified = $2, export_verify_after = $3 WHERE snapshot_id = $1", id, id == verifiedID, staleDeadline); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}

	wantVerification := func(id string, wantState ownsandv1.SnapshotExportState, wantVerified bool, wantAfter *time.Time) {
		t.Helper()
		var state int16
		var verified bool
		var after *time.Time
		if err := database.Pool.QueryRow(ctx, "SELECT export_state, export_verified, export_verify_after FROM snapshots WHERE snapshot_id = $1", id).
			Scan(&state, &verified, &after); err != nil {
			t.Fatal(err)
		}
		sameDeadline := (after == nil && wantAfter == nil) || (after != nil && wantAfter != nil && after.Equal(*wantAfter))
		if state != int16(wantState) || verified != wantVerified || !sameDeadline {
			t.Fatalf("snapshot %s: state %d, verified %v, deadline %v; want %v, %v, %v", id, state, verified, after, wantState, wantVerified, wantAfter)
		}
	}
	wantVerification(exportedID, exported, false, nil)
	wantVerification(exportingID, exporting, false, nil)
	wantVerification(verifiedID, exported, true, &staleDeadline)

	// A rollback writer can finish an attempt started before the migration
	// and can insert, claim and complete a snapshot after the migration.
	completeLegacyExport(t, database, exportingID, part)
	insertLegacySnapshot(newID)
	claimLegacyExport(t, database, newID, commandID, channelID)
	completeLegacyExport(t, database, newID, part)

	objects := objectstore.NewMemory(clock.Now)
	for _, id := range []string{exportedID, exportingID, newID} {
		objects.PutSized(attemptPrefixOf(orgID, id, commandID)+"1", part.SizeBytes)
	}
	a, err := app.New(app.Options{DB: database, Logger: testenv.Discard(), Now: clock.Now, Objects: objects, ExportVerifyTicks: make(chan time.Time)})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.Run(runCtx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitCtx, stopWaiting := context.WithTimeout(ctx, 10*time.Second)
	defer stopWaiting()
	join, err := testenv.WaitLease(waitCtx, a.Lease)
	if err != nil {
		// No gate pauses this app, so the wait ends with its context.
		join()
		t.Fatal(err)
	}
	join()

	deadline := clock.Now().Add(verifyDelay)
	for _, advance := range []time.Duration{0, verifyDelay - time.Second} {
		clock.Advance(advance)
		a.Control.RunExportVerifyOnce(ctx)
		for _, id := range []string{exportedID, exportingID, newID} {
			wantVerification(id, exported, false, &deadline)
		}
		if got := objects.ListCalls(); got != 0 {
			t.Fatalf("list calls before first-sight deadline = %d, want 0", got)
		}
	}
	clock.Advance(time.Second)
	a.Control.RunExportVerifyOnce(ctx)
	nextClaim := deadline.Add(verifyPoll)
	for _, id := range []string{exportedID, exportingID, newID} {
		wantVerification(id, exported, true, &nextClaim)
	}
	wantVerification(verifiedID, exported, true, &staleDeadline)
	if got := objects.ListCalls(); got != 3 {
		t.Fatalf("list calls = %d, want one for each unverified export", got)
	}
}

type exportVerifyStore struct {
	objectstore.Store
	list func(context.Context, string) ([]objectstore.Object, error)
}

func (s exportVerifyStore) ListPrefix(ctx context.Context, prefix string) ([]objectstore.Object, error) {
	return s.list(ctx, prefix)
}

func (f *exportVerifyFixture) rejectVerificationUpdate(t *testing.T, trigger string) {
	t.Helper()
	for _, sql := range []string{
		`CREATE FUNCTION reject_verification_update() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected verification update failure';
		END $$`,
		trigger,
	} {
		if _, err := f.env.DB.Pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *exportVerifyFixture) allowVerificationUpdate(t *testing.T) {
	t.Helper()
	if _, err := f.env.DB.Pool.Exec(t.Context(), "DROP TRIGGER reject_verification_update ON snapshots"); err != nil {
		t.Fatal(err)
	}
}

func TestExportVerificationScheduleCommitFailure(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	if _, err := f.env.DB.Pool.Exec(t.Context(), "UPDATE snapshots SET export_verify_after = NULL WHERE snapshot_id = $1", f.snapID); err != nil {
		t.Fatal(err)
	}
	f.rejectVerificationUpdate(t, `
		CREATE CONSTRAINT TRIGGER reject_verification_update AFTER UPDATE ON snapshots
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
		WHEN (OLD.export_verify_after IS NULL AND NEW.export_verify_after IS NOT NULL)
		EXECUTE FUNCTION reject_verification_update()`)
	control, requests := r2RetryControl(t, f.env, f.prefix, nil)
	// PostgreSQL stores the deadline with microsecond precision.
	f.env.Clock.Advance(verifyDelay + time.Nanosecond)
	control.RunExportVerifyOnce(t.Context())
	f.wantExported(t, false)
	if _, _, after := f.verification(t); after != nil {
		t.Fatalf("rolled-back deadline = %v, want NULL", after)
	}
	f.wantLogCount(t, "export_verification_scan_failed", 1, "injected verification update failure")
	f.wantLogCount(t, "export_verification_scheduled", 0)

	f.allowVerificationUpdate(t)
	control.RunExportVerifyOnce(t.Context())
	control.RunExportVerifyOnce(t.Context())
	f.wantExported(t, false)
	_, _, after := f.verification(t)
	if want := f.env.Clock.Now().Add(verifyDelay).Truncate(time.Microsecond); after == nil || !after.Equal(want) {
		t.Fatalf("committed deadline = %v, want %v", after, want)
	}
	if got := requests(); len(got) != 0 {
		t.Fatalf("R2 requests while scheduling = %q, want none", got)
	}
	f.wantLogCount(t, "export_verification_scheduled", 1, `"level":"INFO"`,
		`"snapshot_id":"`+f.snapID+`"`, `"verify_after":"`+after.UTC().Format(time.RFC3339Nano)+`"`)
}

func TestExportVerificationScheduleBatchRollback(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	due := f.seedOlderExportVerifications(t, 1)[0]
	_, _, originalDue := due.verification(t)
	if _, err := f.env.DB.Pool.Exec(t.Context(), "UPDATE snapshots SET export_verify_after = NULL WHERE snapshot_id = $1", f.snapID); err != nil {
		t.Fatal(err)
	}
	// The unset deadline sorts first. Reject only the later row's update.
	f.rejectVerificationUpdate(t, `
		CREATE TRIGGER reject_verification_update BEFORE UPDATE OF export_verify_after ON snapshots
		FOR EACH ROW WHEN (OLD.created_by_id = 'verification-fault')
		EXECUTE FUNCTION reject_verification_update()`)
	f.run(verifyDelay)
	if _, _, after := f.verification(t); after != nil {
		t.Fatalf("rolled-back first deadline = %v, want NULL", after)
	}
	if _, _, after := due.verification(t); after == nil || !after.Equal(*originalDue) {
		t.Fatalf("later deadline = %v, want %v", after, originalDue)
	}
	if got := f.env.Objects.ListCalls(); got != 0 {
		t.Fatalf("R2 listings after failed claim = %d, want 0", got)
	}
	f.wantLogCount(t, "export_verification_scan_failed", 1, "injected verification update failure")
	f.wantLogCount(t, "export_verification_scheduled", 0)
}

func TestExportVerificationApplyCommitFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		missingPart bool
	}{
		{name: "matching listing"},
		{name: "missing part", missingPart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExportVerifyFixture(t)
			command, _ := exportColumns(t, f.env, f.snapID)
			snapshotField := `"snapshot_id":"` + f.snapID + `"`
			commandField := `"command_id":"` + command + `"`
			before := manifestHashes(t, f.env, f.snapID)
			f.rejectVerificationUpdate(t, `
				CREATE CONSTRAINT TRIGGER reject_verification_update AFTER UPDATE ON snapshots
				DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
				WHEN (OLD.export_state IS DISTINCT FROM NEW.export_state OR OLD.export_verified IS DISTINCT FROM NEW.export_verified)
				EXECUTE FUNCTION reject_verification_update()`)
			const partXML = "<Contents><Key>%s</Key><Size>1048576</Size></Contents>"
			contents := fmt.Sprintf(partXML, f.part1)
			if !tc.missingPart {
				contents += fmt.Sprintf(partXML, f.part2)
			}
			listing := "<ListBucketResult>" + contents + "</ListBucketResult>"
			pages := []r2ListingPage{{body: listing}, {body: listing}}
			control, requests := r2RetryControl(t, f.env, f.prefix, pages)
			f.env.Clock.Advance(verifyDelay)
			control.RunExportVerifyOnce(t.Context())
			f.wantExported(t, false)
			_, _, after := f.verification(t)
			if want := f.env.Clock.Now().Add(verifyPoll); after == nil || !after.Equal(want) {
				t.Fatalf("retry deadline = %v, want %v", after, want)
			}
			if got := manifestHashes(t, f.env, f.snapID); !slices.EqualFunc(got, before, bytes.Equal) {
				t.Fatal("failed commit changed the manifest")
			}
			if got := cleanupJobs(t, f.env); len(got) != 0 {
				t.Fatalf("failed commit queued clean-up: %v", got)
			}
			f.wantLogCount(t, "export_verification_retry", 1, snapshotField, commandField, `"reason":"database_error"`, "injected verification update failure")
			f.wantLogCount(t, "export_verified", 0)
			f.wantLogCount(t, "export_verification_failed", 0)

			f.allowVerificationUpdate(t)
			f.env.Clock.Advance(verifyPoll)
			control.RunExportVerifyOnce(t.Context())
			if got := requests(); !slices.Equal(got, []string{"list ", "list "}) {
				t.Fatalf("R2 requests across failed apply and retry = %q, want two listings", got)
			}
			if tc.missingPart {
				f.wantFailed(t, "missing_part", f.part2)
				f.wantLogCount(t, "export_verification_failed", 1, `"level":"WARN"`, snapshotField, commandField,
					`"reason":"missing_part"`, `"object_key":"`+f.part2+`"`)
				f.wantLogCount(t, "export_verified", 0)
			} else {
				f.wantExported(t, true)
				f.wantLogCount(t, "export_verified", 1, `"level":"INFO"`, snapshotField, commandField)
				f.wantLogIntField(t, "export_verified", "parts", 2)
				f.wantLogCount(t, "export_verification_failed", 0)
			}
		})
	}
}

// seedOlderExportVerifications adds due exports ahead of f's export. Each
// has a distinct attempt and a one-part manifest that matches the store.
func (f *exportVerifyFixture) seedOlderExportVerifications(t *testing.T, count int) []*exportVerifyFixture {
	t.Helper()
	rows, err := f.env.DB.Pool.Query(context.Background(), `
		WITH older AS (
			INSERT INTO snapshots (
				snapshot_id, organization_id, source_sandbox_id, state, export_state, guest_os,
				host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode, created_by_kind,
				created_by_id, create_time, export_command_id, export_verify_after
			)
			SELECT gen_random_uuid(), organization_id, source_sandbox_id, state, export_state,
				guest_os, host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode,
				created_by_kind, 'verification-fault', create_time, gen_random_uuid(),
				export_verify_after - n * interval '1 second'
			FROM snapshots CROSS JOIN generate_series(1, $2::integer) AS n
			WHERE snapshot_id = $1
			RETURNING snapshot_id, export_command_id
		), parts AS (
			INSERT INTO snapshot_parts (snapshot_id, part_number, size_bytes, sha256)
			SELECT snapshot_id, 1, 1, decode(repeat('00', 32), 'hex') FROM older
			RETURNING snapshot_id
		)
		SELECT snapshot_id::text, export_command_id::text FROM older JOIN parts USING (snapshot_id)`, f.snapID, count)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var older []*exportVerifyFixture
	for rows.Next() {
		var id, command string
		if err := rows.Scan(&id, &command); err != nil {
			t.Fatal(err)
		}
		prefix := attemptPrefixOf(f.org.ID, id, command)
		f.env.Objects.PutSized(prefix+"1", 1)
		older = append(older, &exportVerifyFixture{env: f.env, snapID: id})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(older) != count {
		t.Fatalf("seeded %d older exports, want %d", len(older), count)
	}
	return older
}

func TestExportVerificationRotatesRetries(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"r2_list_failed", "database_error"} {
		t.Run(reason, func(t *testing.T) {
			ctx := context.Background()
			f := newExportVerifyFixture(t)
			older := f.seedOlderExportVerifications(t, 50)
			faults := true
			var listed []string
			f.env.App.Service.Objects = exportVerifyStore{Store: f.env.Objects, list: func(ctx context.Context, prefix string) ([]objectstore.Object, error) {
				listed = append(listed, prefix)
				if reason == "r2_list_failed" && faults && prefix != f.prefix {
					return nil, errors.New("injected listing error")
				}
				return f.env.Objects.ListPrefix(ctx, prefix)
			}}
			if reason == "database_error" {
				// Reject the verification write for older rows after the
				// claim has committed and listing has succeeded.
				_, err := f.env.DB.Pool.Exec(ctx, `
					CREATE FUNCTION reject_export_verification() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN
						RAISE EXCEPTION 'injected apply error';
					END;
					$$;
					CREATE TRIGGER reject_export_verification
					BEFORE UPDATE OF export_verified ON snapshots FOR EACH ROW
					WHEN (NEW.export_verified AND OLD.created_by_id = 'verification-fault')
					EXECUTE FUNCTION reject_export_verification()`)
				if err != nil {
					t.Fatal(err)
				}
			}

			f.run(verifyDelay)
			if len(listed) != 50 {
				t.Fatalf("first pass listed %d prefixes, want 50", len(listed))
			}
			f.wantExported(t, false)
			firstRetry := f.env.Clock.Now().Add(verifyPoll)
			for _, job := range older {
				_, _, after := job.verification(t)
				if after == nil || !after.Equal(firstRetry) {
					t.Fatalf("first retry for %s = %v, want %v", job.snapID, after, firstRetry)
				}
			}

			listed = nil
			f.run(verifyPoll)
			if len(listed) != 50 || listed[0] != f.prefix {
				t.Fatalf("second pass listed %d prefixes, want 50 starting with %s", len(listed), f.prefix)
			}
			f.wantExported(t, true)
			for _, job := range older {
				job.wantExported(t, false)
				if got := len(manifestHashes(t, f.env, job.snapID)); got != 1 {
					t.Fatalf("manifest for %s has %d parts after failure, want 1", job.snapID, got)
				}
			}
			if got := len(cleanupJobs(t, f.env)); got != 0 {
				t.Fatalf("%d clean-up jobs after failures, want none", got)
			}
			f.wantLog(t, `"msg":"export_verification_retry"`, `"reason":"`+reason+`"`)

			faults = false
			if reason == "database_error" {
				if _, err := f.env.DB.Pool.Exec(ctx, "DROP TRIGGER reject_export_verification ON snapshots"); err != nil {
					t.Fatal(err)
				}
			}
			f.run(verifyPoll)
			for _, job := range older {
				job.wantExported(t, true)
			}
		})
	}
}

func TestExportVerificationIgnoresStaleWork(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"replace after listing error", "replace before apply", "verify before apply", "delete before apply"} {
		t.Run(action, func(t *testing.T) {
			f := newExportVerifyFixture(t)
			replacementDeadline := f.exportedAt.Add(2 * verifyDelay)
			var calls int
			f.env.App.Service.Objects = exportVerifyStore{Store: f.env.Objects, list: func(ctx context.Context, prefix string) ([]objectstore.Object, error) {
				calls++
				if prefix != f.prefix {
					t.Fatalf("listed %s, want %s", prefix, f.prefix)
				}
				pool := f.env.DB.Pool
				var err error
				switch action {
				case "replace after listing error", "replace before apply":
					_, err = pool.Exec(ctx, "UPDATE snapshots SET export_command_id = gen_random_uuid(), export_verify_after = $2 WHERE snapshot_id = $1", f.snapID, replacementDeadline)
				case "verify before apply":
					_, err = pool.Exec(ctx, "UPDATE snapshots SET export_verified = true WHERE snapshot_id = $1", f.snapID)
				case "delete before apply":
					_, err = pool.Exec(ctx, "DELETE FROM snapshots WHERE snapshot_id = $1", f.snapID)
				}
				if err != nil {
					t.Fatal(err)
				}
				if action == "replace after listing error" {
					return nil, errors.New("injected listing error")
				}
				// A missing part would fail the export if the result applied.
				return nil, nil
			}}

			f.run(verifyDelay)
			if calls != 1 {
				t.Fatalf("list calls = %d, want 1", calls)
			}
			switch action {
			case "replace after listing error", "replace before apply":
				f.wantExported(t, false)
				_, _, after := f.verification(t)
				if after == nil || !after.Equal(replacementDeadline) {
					t.Fatalf("replacement deadline = %v, want %v", after, replacementDeadline)
				}
				f.run(verifyDelay - time.Second)
				if calls != 1 {
					t.Fatalf("list calls before the replacement deadline = %d, want 1", calls)
				}
			case "verify before apply":
				f.wantExported(t, true)
			case "delete before apply":
				var exists bool
				if err := f.env.DB.Pool.QueryRow(context.Background(), "SELECT EXISTS (SELECT 1 FROM snapshots WHERE snapshot_id = $1)", f.snapID).Scan(&exists); err != nil || exists {
					t.Fatalf("snapshot exists = %v after deletion, query error = %v", exists, err)
				}
			}
			if got := len(cleanupJobs(t, f.env)); got != 0 {
				t.Fatalf("stale work created %d clean-up jobs, want none", got)
			}
			f.wantLogCount(t, "export_verified", 0)
			f.wantLogCount(t, "export_verification_failed", 0)
		})
	}
}

func startExportVerifyPass(t *testing.T, f *exportVerifyFixture) <-chan struct{} {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.env.App.Control.RunExportVerifyOnce(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		waitExportVerifySignal(t, done, "verifier pass to exit during cleanup")
	})
	return done
}

// startExportVerifyApply pauses the listing so the test goroutine can take
// the fixture lock after claim. The listing callback never uses the test's
// transaction, even if the test exits before the listing resumes.
func startExportVerifyApply(t *testing.T, f *exportVerifyFixture, lock func(context.Context) error) <-chan struct{} {
	t.Helper()
	listing := make(chan context.Context, 1)
	resume := make(chan struct{})
	f.env.App.Service.Objects = exportVerifyStore{Store: f.env.Objects, list: func(ctx context.Context, _ string) ([]objectstore.Object, error) {
		listing <- ctx
		select {
		case <-resume:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	done := startExportVerifyPass(t, f)
	select {
	case ctx := <-listing:
		if err := lock(ctx); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the verifier did not list the export")
	}
	close(resume)
	return done
}

func waitExportVerifySignal(t *testing.T, signal <-chan struct{}, event string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", event)
	}
}

func TestExportVerificationHandoverCancelsListing(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t, func(o *app.Options) {
		o.LeaseRenewTicks = make(chan time.Time)
	})
	peer := f.env.StartPeer()
	older := f.seedOlderExportVerifications(t, 1)[0]
	before := manifestHashes(t, f.env, older.snapID)
	started, canceled, resume := make(chan struct{}), make(chan struct{}), make(chan struct{})
	releaseListing := sync.OnceFunc(func() { close(resume) })
	defer releaseListing()
	var listed []string
	f.env.App.Service.Objects = exportVerifyStore{Store: f.env.Objects, list: func(ctx context.Context, prefix string) ([]objectstore.Object, error) {
		listed = append(listed, prefix)
		if len(listed) == 1 {
			context.AfterFunc(ctx, func() { close(canceled) })
			close(started)
			<-resume
		}
		// Simulate a successful response that arrives despite cancellation.
		return nil, nil
	}}
	f.env.Clock.Advance(verifyDelay)
	done := startExportVerifyPass(t, f)
	waitExportVerifySignal(t, started, "the first holder to list")
	f.env.App.Lease.Release()
	runHandoverLease(t, peer)
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Error("takeover did not cancel the listing while the old service was running")
	}
	if err := t.Context().Err(); err != nil {
		t.Fatalf("test context ended during lease handover: %v", err)
	}
	releaseListing()
	waitExportVerifySignal(t, done, "the old pass to exit")
	if len(listed) != 1 || listed[0] == f.prefix {
		t.Errorf("old holder listings = %v, want only the older export", listed)
	}
	older.wantExported(t, false)
	f.wantExported(t, false)
	if got := manifestHashes(t, f.env, older.snapID); !slices.EqualFunc(got, before, bytes.Equal) {
		t.Fatal("late result changed the older export's manifest")
	}
	if got := len(f.manifest(t)); got != 2 {
		t.Fatalf("later export manifest has %d parts, want 2", got)
	}
	if got := cleanupJobs(t, f.env); len(got) != 0 {
		t.Fatalf("old pass queued cleanup: %v", got)
	}
	t.Log("takeover canceled the pending listing, discarded the late mismatch and stopped before the second listing")

	f.env.Clock.Advance(verifyPoll - time.Second)
	peer.App.Control.RunExportVerifyOnce(t.Context())
	if got := f.env.Objects.ListCalls(); got != 0 {
		t.Fatalf("successor listed %d prefixes before their retry deadlines", got)
	}
	f.env.Clock.Advance(time.Second)
	peer.App.Control.RunExportVerifyOnce(t.Context())
	older.wantExported(t, true)
	f.wantExported(t, true)
	if got := f.env.Objects.ListCalls(); got != 2 {
		t.Fatalf("successor listed %d prefixes, want 2", got)
	}
	t.Log("the successor verified both exports at the existing retry deadline")
}

func TestExportVerificationLeaseReacquisitionFencesApply(t *testing.T) {
	t.Parallel()
	ticks := make(chan time.Time, 1)
	f := newExportVerifyFixture(t, func(o *app.Options) { o.LeaseRenewTicks = ticks })
	oldEpoch, _ := f.env.App.Lease.Ownership()
	before := manifestHashes(t, f.env, f.snapID)
	tx := beginFixtureLock(t, f.env.DB.Pool)
	defer rollbackFixtureLock(t, tx)
	f.env.Clock.Advance(verifyDelay)
	// Keep the snapshot locked until after same-instance reacquisition.
	done := startExportVerifyApply(t, f, func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, fixtureLockTimeout)
		defer cancel()
		_, err := tx.Exec(ctx, "SELECT 1 FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", f.snapID)
		return err
	})
	pid := waitForBlockedFixtureQuery(t, f.env, "SELECT export_state,%FROM snapshots%FOR UPDATE", tx.Conn().PgConn().PID())
	f.env.App.Lease.Release()
	ticks <- time.Now()
	f.env.WaitForLease()
	if epoch, held := f.env.App.Lease.Ownership(); !held || epoch == oldEpoch {
		t.Fatal("original holder did not acquire a new lease period")
	}
	finishFixtureLock(t, "roll back", tx.Rollback)
	waitExportVerifySignal(t, done, "the old apply to exit")
	f.wantExported(t, false)
	if got := manifestHashes(t, f.env, f.snapID); !slices.EqualFunc(got, before, bytes.Equal) {
		t.Fatal("outdated apply changed the manifest")
	}
	if jobs := cleanupJobs(t, f.env); len(jobs) != 0 {
		t.Fatalf("outdated apply queued cleanup: %v", jobs)
	}
	// The canceled connection can still hold the row until PostgreSQL
	// finishes the transaction. A claim skips locked snapshots.
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	expected := fmt.Sprintf("canceled export verification apply transaction (PID %d) to end", pid)
	if err := pollFixtureLockWait(ctx, t, f.env.DB.Pool, expected, func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		var ended bool
		err := conn.QueryRow(ctx, `SELECT NOT EXISTS (
			SELECT 1 FROM pg_catalog.pg_stat_activity
			WHERE datname = current_database() AND pid = $1 AND xact_start IS NOT NULL)`, int32(pid)).Scan(&ended)
		return ended, err
	}); err != nil {
		t.Fatal(err)
	}
	f.env.App.Service.Objects = f.env.Objects
	f.run(verifyPoll)
	f.wantExported(t, true)
	t.Log("same-instance reacquisition fenced the blocked apply and allowed a matching retry")
}

func TestExportVerificationLeaseTakeoverFencesClaim(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t, func(o *app.Options) {
		o.LeaseRenewTicks = make(chan time.Time)
	})
	peer := f.env.StartPeer()
	_, _, original := f.verification(t)
	// Claims skip locked rows, so use a table lock to pause the statement
	// after the pass has captured its period and before it can lock rows.
	tx := holdFixtureLock(t, f.env.DB.Pool, "LOCK TABLE snapshots IN EXCLUSIVE MODE")
	defer rollbackFixtureLock(t, tx)
	f.env.Clock.Advance(verifyDelay)
	done := startExportVerifyPass(t, f)
	waitForBlockedFixtureQuery(t, f.env, "%FROM snapshots WHERE export_state%FOR UPDATE SKIP LOCKED", tx.Conn().PgConn().PID())
	f.env.App.Lease.Release()
	runHandoverLease(t, peer)
	finishFixtureLock(t, "roll back", tx.Rollback)
	waitExportVerifySignal(t, done, "the old claim to exit")
	f.wantExported(t, false)
	if _, _, after := f.verification(t); after == nil || !after.Equal(*original) {
		t.Fatalf("old claim deadline = %v, want %v", after, original)
	}
	if got := f.env.Objects.ListCalls(); got != 0 {
		t.Fatalf("old claim made %d listings", got)
	}

	peer.App.Service.Objects = exportVerifyStore{Store: peer.Objects, list: func(context.Context, string) ([]objectstore.Object, error) {
		return []objectstore.Object{{Key: f.part1, Size: 1 << 20}}, nil
	}}
	peer.App.Control.RunExportVerifyOnce(t.Context())
	f.wantFailed(t, "missing_part", f.part2)
	t.Log("the old pass left the deadline intact and the successor applied a missing-part result")
}

func TestExportVerificationLeaseDatabaseExpiryFencesWrites(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"claim", "apply"} {
		t.Run(phase, func(t *testing.T) {
			f := newExportVerifyFixture(t, func(o *app.Options) {
				o.LeaseRenewTicks = make(chan time.Time)
			})
			_, _, original := f.verification(t)
			tx := beginFixtureLock(t, f.env.DB.Pool)
			defer rollbackFixtureLock(t, tx)
			lock := func(ctx context.Context) error {
				ctx, cancel := context.WithTimeout(ctx, fixtureLockTimeout)
				defer cancel()
				_, err := tx.Exec(ctx, "SELECT 1 FROM instance_leases WHERE lease_name = $1 FOR UPDATE", lease.Name)
				return err
			}
			f.env.Clock.Advance(verifyDelay)
			var done <-chan struct{}
			if phase == "claim" {
				if err := lock(t.Context()); err != nil {
					t.Fatal(err)
				}
				done = startExportVerifyPass(t, f)
			} else {
				done = startExportVerifyApply(t, f, lock)
			}
			waitForBlockedFixtureQuery(t, f.env, "%FROM instance_leases%FOR SHARE", tx.Conn().PgConn().PID())
			// Expire the shared row while the local period still reports held.
			expireCtx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
			defer cancel()
			if _, err := tx.Exec(expireCtx, "UPDATE instance_leases SET expire_time = clock_timestamp() WHERE lease_name = $1", lease.Name); err != nil {
				t.Fatal(err)
			}
			finishFixtureLock(t, "commit", tx.Commit)
			waitExportVerifySignal(t, done, "the attempt with an expired database lease to exit")
			if !f.env.App.Lease.Held() {
				t.Fatal("local lease ended before the write guard could be observed")
			}
			f.wantExported(t, false)
			if phase == "claim" {
				if _, _, after := f.verification(t); after == nil || !after.Equal(*original) {
					t.Fatalf("expired claim deadline = %v, want %v", after, original)
				}
				if got := f.env.Objects.ListCalls(); got != 0 {
					t.Fatalf("expired claim made %d listings", got)
				}
			}
			if got := len(f.manifest(t)); got != 2 {
				t.Fatalf("manifest has %d parts after lease expiry, want 2", got)
			}
			if jobs := cleanupJobs(t, f.env); len(jobs) != 0 {
				t.Fatalf("expired write queued cleanup: %v", jobs)
			}
			t.Log("the database clock rejected the write while the local lease still appeared current")
		})
	}
}

// TestExportVerificationRetriesInconsistentListing checks that a listing which
// reports one key with different sizes, in either order, leaves the export
// unverified and logs a distinct retry reason, that a later coherent listing
// verifies it, and that identical duplicate entries stay consistent.
func TestExportVerificationRetriesInconsistentListing(t *testing.T) {
	t.Parallel()
	const size = 1 << 20
	tests := []struct {
		name       string
		listing    func(f *exportVerifyFixture) []objectstore.Object
		wantRetry  bool
		wantVerify bool
	}{
		{
			name: "conflicting sizes, matching size first",
			listing: func(f *exportVerifyFixture) []objectstore.Object {
				return []objectstore.Object{{Key: f.part1, Size: size}, {Key: f.part2, Size: size}, {Key: f.part1, Size: size + 1}}
			},
			wantRetry: true,
		},
		{
			name: "conflicting sizes, matching size last",
			listing: func(f *exportVerifyFixture) []objectstore.Object {
				return []objectstore.Object{{Key: f.part1, Size: size + 1}, {Key: f.part2, Size: size}, {Key: f.part1, Size: size}}
			},
			wantRetry: true,
		},
		{
			name: "identical duplicate entries",
			listing: func(f *exportVerifyFixture) []objectstore.Object {
				return []objectstore.Object{{Key: f.part1, Size: size}, {Key: f.part2, Size: size}, {Key: f.part1, Size: size}}
			},
			wantVerify: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newExportVerifyFixture(t)
			var mu sync.Mutex
			conflicting := true
			f.env.App.Service.Objects = exportVerifyStore{Store: f.env.Objects, list: func(ctx context.Context, prefix string) ([]objectstore.Object, error) {
				mu.Lock()
				defer mu.Unlock()
				if conflicting {
					return tt.listing(f), nil
				}
				return f.env.Objects.ListPrefix(ctx, prefix)
			}}
			f.run(verifyDelay)
			if tt.wantVerify {
				f.wantExported(t, true)
				f.wantLogCount(t, "export_verification_retry", 0)
				f.wantLogCount(t, "export_verified", 1)
				return
			}
			f.wantExported(t, false)
			if got := len(manifestHashes(t, f.env, f.snapID)); got != 2 {
				t.Fatalf("manifest has %d parts after an inconsistent listing, want 2", got)
			}
			if got := len(cleanupJobs(t, f.env)); got != 0 {
				t.Fatalf("%d clean-up jobs after an inconsistent listing, want none", got)
			}
			f.wantLogCount(t, "export_verification_retry", 1, `"reason":"inconsistent_listing"`, `"object_key":"`+f.part1+`"`)
			f.wantLogCount(t, "export_verification_failed", 0)

			mu.Lock()
			conflicting = false
			mu.Unlock()
			f.run(verifyPoll)
			f.wantExported(t, true)
			f.wantLogCount(t, "export_verified", 1)
		})
	}
}

func TestExportVerificationLeaseRenewalKeepsListing(t *testing.T) {
	t.Parallel()
	clock := testenv.NewClock()
	ticks := make(chan time.Time, 1)
	f := newExportVerifyFixture(t, func(o *app.Options) {
		o.LeaseDeadlineNow = clock.Now
		o.LeaseRenewTicks = ticks
	})
	// Start the listing with only 10 seconds left in the initial period.
	clock.Advance(20 * time.Second)
	started := make(chan context.Context, 1)
	resume := make(chan struct{})
	releaseListing := sync.OnceFunc(func() { close(resume) })
	defer releaseListing()
	f.env.App.Service.Objects = exportVerifyStore{Store: f.env.Objects, list: func(ctx context.Context, prefix string) ([]objectstore.Object, error) {
		started <- ctx
		<-resume
		return f.env.Objects.ListPrefix(ctx, prefix)
	}}
	f.env.Clock.Advance(verifyDelay)
	done := startExportVerifyPass(t, f)
	var listCtx context.Context
	select {
	case listCtx = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the verifier did not start a listing")
	}
	if deadline, ok := listCtx.Deadline(); !ok || time.Until(deadline) < 45*time.Second {
		t.Fatalf("listing deadline = %v, want the listing timeout independent of the first lease expiry", deadline)
	}
	owner := f.env.App.Lease
	var period *lease.Period
	if !owner.WhileHeld(func(p *lease.Period) { period = p }) {
		t.Fatal("lease ended before renewal")
	}
	ticks <- time.Now()
	testenv.Eventually(t, "the initial lease period to renew", func() bool {
		ctx, cancel := period.Context(t.Context())
		defer cancel()
		deadline, _ := ctx.Deadline()
		return time.Until(deadline) > 20*time.Second
	})
	clock.Advance(11 * time.Second)
	if listCtx.Err() != nil || !owner.Held() {
		t.Fatalf("renewal did not keep the original listing active: %v", listCtx.Err())
	}
	releaseListing()
	waitExportVerifySignal(t, done, "the renewed pass to exit")
	f.wantExported(t, true)
	t.Log("the listing stayed active past the initial lease expiry and its matching result committed")
}
