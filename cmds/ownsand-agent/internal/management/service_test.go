// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func fixture(t *testing.T, log io.Writer) *Service {
	t.Helper()
	// The store layout is private test data. Create only the inventory
	// directories these tests need so Windows runs the protocol fixtures
	// without needing the service account to apply an administrative DACL.
	st, err := store.OpenForRead(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{store.SandboxesDir, store.ImagesDir, store.SnapshotsDir} {
		if err := os.Mkdir(st.Path(dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return &Service{cfg: config.Config{StateDir: st.Dir()}, st: st, logger: slog.New(slog.NewJSONHandler(log, nil)), supported: true}
}

func sendRequest(t *testing.T, s *Service, line string) response {
	t.Helper()
	c, peer := net.Pipe()
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer peer.Close()
		s.handle(t.Context(), peer)
	}()
	if _, err := io.WriteString(c, line); err != nil {
		t.Fatal(err)
	}
	var reply response
	if err := json.NewDecoder(c).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	<-done
	return reply
}

func TestEnrollmentRetryWithLostResponseAndOrganizationConflict(t *testing.T) {
	cp := testcp.New(t)
	cp.ConsumeEnrollToken()
	cp.DropNextEnrollResponse()
	var log bytes.Buffer
	s := fixture(t, &log)
	s.cfg.APIURLOverride = cp.URL
	payload, err := json.Marshal(request{Action: enroll, OrganizationID: testcp.OrganizationID, Token: testcp.Token})
	if err != nil {
		t.Fatal(err)
	}
	line := string(payload) + "\n"
	if got := sendRequest(t, s, line); got.Error != enrollmentFailed {
		t.Fatalf("lost response: %+v", got)
	}
	if got := sendRequest(t, s, "{\"action\":\"status\"}\n"); !got.EnrollmentPending || got.PendingOrganizationID != testcp.OrganizationID || got.DeviceID != "" || got.Error != "" {
		t.Fatalf("pending: %+v", got)
	}
	wrong, _ := uuidv7.NewString()
	if got := s.execute(t.Context(), request{Action: enroll, OrganizationID: wrong, Token: testcp.Token}); got.Error != conflict {
		t.Fatalf("changed pending organization: %+v", got)
	}
	before := cp.ConsumedEnrollDeviceID()
	if before == "" {
		t.Fatal("the server did not consume the token")
	}
	// Simulate a service restart with only the saved key, then a second
	// retry after the desktop lost the successful local reply.
	s = &Service{st: s.st, cfg: s.cfg, supported: true, logger: s.logger}
	for range 2 {
		got := sendRequest(t, s, line)
		if got.Error != "" || got.DeviceID != before || got.OrganizationID != testcp.OrganizationID || got.EnrollmentPending {
			t.Fatalf("retry: %+v", got)
		}
	}
	if keys := cp.EnrollPublicKeys(); len(keys) != 2 || !bytes.Equal(keys[0], keys[1]) {
		t.Fatalf("expected two calls with the same key, got %d calls", len(keys))
	}
	other, _ := uuidv7.NewString()
	for _, a := range []action{enroll, pause, resume, image} {
		if got := s.execute(t.Context(), request{Action: a, OrganizationID: other}); got.Error != conflict {
			t.Fatalf("%s from another organization: %+v", a, got)
		}
	}
	if got := s.execute(t.Context(), request{Action: status}); got.DeviceID != before || got.OrganizationID != testcp.OrganizationID {
		t.Fatalf("registration changed: %+v", got)
	}
	if strings.Contains(log.String(), testcp.Token) {
		t.Fatal("enrollment token in log")
	}
}

func TestIPCRejectsUntrustedFieldsAndMultipleValues(t *testing.T) {
	var log bytes.Buffer
	s := fixture(t, &log)
	for _, line := range []string{
		`{"action":"enroll","api_url":"untrusted"}`,
		`{"action":"status","token":"must-not-be-logged"}`,
		`{"action":"status"} {"action":"resume"}`,
		`{"action":"must-not-be-logged"}`,
		`{"action":"impact","path":"untrusted"}`,
		strings.Repeat(" ", 8191),
	} {
		if got := sendRequest(t, s, line+"\n"); got.Error != invalid {
			t.Fatalf("invalid request got %+v", got)
		}
	}
	if strings.Contains(log.String(), "must-not-be-logged") {
		t.Fatal("untrusted input in log")
	}
}

func TestPreflightBeforeEnrollment(t *testing.T) {
	s := fixture(t, io.Discard)
	s.supported = false
	if got := s.execute(t.Context(), request{Action: status}); got.Supported || got.Error != "" {
		t.Fatalf("unsupported status: %+v", got)
	}
	if got := s.execute(t.Context(), request{Action: enroll, Token: testcp.Token, OrganizationID: testcp.OrganizationID}); got.Error != unavailable {
		t.Fatalf("unsupported enrollment: %+v", got)
	}
	if got := s.execute(t.Context(), request{Action: pause, OrganizationID: testcp.OrganizationID}); got.Error != notEnrolled {
		t.Fatalf("pause: %+v", got)
	}
	if _, err := s.Identity(context.Background()); err != store.ErrNotFound {
		t.Fatalf("legacy startup: %v", err)
	}
}

func TestImpactListsLiveRecordsAndRejectsUnreadableInventory(t *testing.T) {
	s := fixture(t, io.Discard)
	for name, state := range map[string]ownsandv1.SandboxState{
		"b": ownsandv1.SandboxState_SANDBOX_STATE_PAUSED,
		"a": ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		"c": ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
	} {
		if err := s.st.SaveSandbox(name, &sandboxes.Record{SandboxID: name, State: state}); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{store.ImagesDir, store.SnapshotsDir} {
		if err := os.Mkdir(s.st.Path(dir, "item"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	got := s.execute(t.Context(), request{Action: impact})
	if got.Error != "" || !slices.Equal(got.SandboxIDs, []string{"a", "b"}) || got.Images != 1 || got.Snapshots != 1 || got.Sandboxes != 2 {
		t.Fatalf("impact: %+v", got)
	}
	if err := s.st.SaveSandbox("invalid", nil); err != nil {
		t.Fatal(err)
	}
	if got := s.execute(t.Context(), request{Action: impact}); got.Error != unavailable || got.Sandboxes != 0 {
		t.Fatalf("partial inventory: %+v", got)
	}
}
