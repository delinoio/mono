// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// signerCountingStore counts every signer call of an in-memory store, so a
// test can prove that a denied request never reached a signer.
type signerCountingStore struct {
	*objectstore.Memory
	calls atomic.Int64
}

// PresignPut implements objectstore.Store.
func (s *signerCountingStore) PresignPut(key string, ttl time.Duration) (string, time.Time, error) {
	s.calls.Add(1)
	return s.Memory.PresignPut(key, ttl)
}

// PresignGet implements objectstore.Store.
func (s *signerCountingStore) PresignGet(key string, ttl time.Duration) (string, time.Time, error) {
	s.calls.Add(1)
	return s.Memory.PresignGet(key, ttl)
}

// TestEarlySignedURLDenialsLogOnce checks that each refusal that happens
// before the signing transaction returns its documented error grant without
// URLs, never reaches a signer, and logs exactly one signed_url_denied with
// the device, snapshot, channel and operation, a fixed reason and no raw
// request field.
func TestEarlySignedURLDenialsLogOnce(t *testing.T) {
	t.Parallel()
	const rawSnapshotID = "raw-client-snapshot-id-must-not-be-logged"
	oversized := make([]int32, 10001)
	for i := range oversized {
		oversized[i] = int32(i + 1)
	}
	tests := []struct {
		name         string
		noStorage    bool
		snapshotID   string // empty means a generated valid ID
		parts        []int32
		wantCode     ownsandv1.ErrorCode
		wantReason   string
		wantSnapshot bool // whether the log carries the (valid) snapshot ID
	}{
		{name: "no storage", noStorage: true, parts: []int32{1}, wantCode: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION,
			wantReason: "snapshot export storage is not configured", wantSnapshot: true},
		{name: "empty part list", parts: nil, wantCode: ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT,
			wantReason: "invalid signed URL request", wantSnapshot: true},
		{name: "oversized part list", parts: oversized, wantCode: ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT,
			wantReason: "invalid signed URL request", wantSnapshot: true},
		{name: "invalid snapshot ID", snapshotID: rawSnapshotID, parts: []int32{1}, wantCode: ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT,
			wantReason: "invalid signed URL request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := &signerCountingStore{}
			env := testenv.New(t, func(o *app.Options) {
				if tt.noStorage {
					o.Objects = nil
					return
				}
				store.Memory = objectstore.NewMemory(o.Now)
				o.Objects = store
			})
			org := env.NewOrg("alice")
			dev, agent := setupAgent(t, env, org, nil)
			snapID := tt.snapshotID
			if snapID == "" {
				var err error
				if snapID, err = uuidv7.NewString(); err != nil {
					t.Fatal(err)
				}
			}
			agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SignedUrlRequest{SignedUrlRequest: &ownsandv1.SignedUrlRequest{
				RequestId: "early", SnapshotId: snapID, Operation: ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_UPLOAD, PartNumbers: tt.parts,
			}}})
			grant := waitGrant(agent, "early")
			if grant.GetError().GetCode() != tt.wantCode || grant.GetError().GetMessage() != tt.wantReason || len(grant.GetPartUrls()) != 0 {
				t.Fatalf("grant = %v, want code %v, message %q and no URLs", grant, tt.wantCode, tt.wantReason)
			}
			if got := store.calls.Load(); got != 0 {
				t.Fatalf("signer called %d times", got)
			}
			logs := env.Logs.String()
			if got := strings.Count(logs, `"msg":"signed_url_denied"`); got != 1 {
				t.Fatalf("signed_url_denied logged %d times, want 1:\n%s", got, logs)
			}
			wantSnapshot := `"snapshot_id":""`
			if tt.wantSnapshot {
				wantSnapshot = `"snapshot_id":"` + snapID + `"`
			}
			for _, want := range []string{`"level":"WARN"`, `"device_id":"` + dev.ID + `"`, wantSnapshot, `"channel_id":"`,
				`"operation":"SIGNED_URL_OPERATION_UPLOAD"`, `"reason":"` + tt.wantReason + `"`} {
				if !strings.Contains(logs, want) {
					t.Fatalf("logs lack %s:\n%s", want, logs)
				}
			}
			if strings.Contains(logs, rawSnapshotID) || strings.Contains(logs, "memory://") {
				t.Fatalf("logs carry a raw request field or a signed URL:\n%s", logs)
			}
		})
	}
}
