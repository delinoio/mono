// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	ownsand "github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
)

// TestReplaceDeviceLimitsAgainstTheRealControlPlane drives ReplaceDeviceLimits
// on the real control plane process over the SDK (binary protobuf) and over
// Connect JSON, and checks that a missing value is rejected without a write,
// that an explicit zero is stored and that an API key is denied.
func TestReplaceDeviceLimitsAgainstTheRealControlPlane(t *testing.T) {
	t.Parallel()
	s := newStack(t, stackOptions{noSandboxes: true})
	ctx := s.ctx(2 * time.Minute)
	user := s.userClient(ownsand.TransportAuto)
	stored := func() *ownsandv1.DeviceLimits {
		t.Helper()
		res, err := user.Devices().Get(ctx, &ownsandv1.GetDeviceRequest{OrganizationId: s.orgID, DeviceId: s.deviceID})
		if err != nil {
			t.Fatal(err)
		}
		return res.GetDevice().GetLimits()
	}
	want := &ownsandv1.DeviceLimits{VcpuCount: 8, MemoryMib: 16384, DiskGib: 100, VcpuOvercommitPercent: 100} // set by the harness
	if got := stored(); !proto.Equal(got, want) {
		t.Fatalf("initial limits = %v", got)
	}
	full := func() *ownsandv1.DeviceLimitsInput {
		return &ownsandv1.DeviceLimitsInput{VcpuCount: proto.Int32(2), MemoryMib: proto.Int64(2048), DiskGib: proto.Int64(20), VcpuOvercommitPercent: proto.Int32(150)}
	}
	omitters := map[string]func(*ownsandv1.DeviceLimitsInput){
		"vcpu_count":              func(l *ownsandv1.DeviceLimitsInput) { l.VcpuCount = nil },
		"memory_mib":              func(l *ownsandv1.DeviceLimitsInput) { l.MemoryMib = nil },
		"disk_gib":                func(l *ownsandv1.DeviceLimitsInput) { l.DiskGib = nil },
		"vcpu_overcommit_percent": func(l *ownsandv1.DeviceLimitsInput) { l.VcpuOvercommitPercent = nil },
	}
	// Binary protobuf through the SDK.
	for field, omit := range omitters {
		l := full()
		omit(l)
		_, err := user.Devices().ReplaceLimits(ctx, &ownsandv1.ReplaceDeviceLimitsRequest{OrganizationId: s.orgID, DeviceId: s.deviceID, Limits: l})
		if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "limits."+field) {
			t.Errorf("binary: omit %s: %v", field, err)
		}
	}
	// Connect JSON on the wire: an omitted field is absent from the object.
	post := func(token string, body map[string]any) (int, []byte) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.apiURL+"/delino.ownsand.v1.DeviceService/ReplaceDeviceLimits", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, err := readResponseBody(res)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, out
	}
	jsonLimits := func(omit string) map[string]any {
		l := map[string]any{"vcpuCount": 2, "memoryMib": "2048", "diskGib": "20", "vcpuOvercommitPercent": 150}
		keys := map[string]string{"vcpu_count": "vcpuCount", "memory_mib": "memoryMib", "disk_gib": "diskGib", "vcpu_overcommit_percent": "vcpuOvercommitPercent"}
		delete(l, keys[omit])
		return map[string]any{"organizationId": s.orgID, "deviceId": s.deviceID, "limits": l}
	}
	for field := range omitters {
		status, body := post(s.userToken(), jsonLimits(field))
		if err := checkReplaceLimitsRejection(status, body, field); err != nil {
			t.Errorf("json: omit %s: %v", field, err)
		}
	}
	if got := stored(); !proto.Equal(got, want) {
		t.Fatalf("limits changed after rejected requests: %v", got)
	}
	// Explicit zeros on the wire as JSON (a present 0) are stored.
	status, body := post(s.userToken(), map[string]any{"organizationId": s.orgID, "deviceId": s.deviceID,
		"limits": map[string]any{"vcpuCount": 0, "memoryMib": "0", "diskGib": "0", "vcpuOvercommitPercent": 100}})
	zeros := &ownsandv1.DeviceLimits{VcpuOvercommitPercent: 100}
	if err := checkReplaceLimitsSuccess(status, body, zeros); err != nil {
		t.Fatalf("json explicit zeros: %v", err)
	}
	if got := stored(); got.GetVcpuCount() != 0 || got.GetMemoryMib() != 0 || got.GetDiskGib() != 0 || got.GetVcpuOvercommitPercent() != 100 {
		t.Fatalf("limits after explicit zeros = %v", got)
	}
	// A complete request restores positive limits, over binary protobuf.
	if _, err := user.Devices().ReplaceLimits(ctx, &ownsandv1.ReplaceDeviceLimitsRequest{OrganizationId: s.orgID, DeviceId: s.deviceID, Limits: full()}); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got.GetVcpuCount() != 2 || got.GetMemoryMib() != 2048 || got.GetDiskGib() != 20 || got.GetVcpuOvercommitPercent() != 150 {
		t.Fatalf("limits after a complete request = %v", got)
	}
	// An API key credential is not accepted in preservation mode either.
	preserve := full()
	preserve.VcpuOvercommitPercent = nil
	_, err := s.apiKeyClient(ownsand.TransportAuto).Devices().ReplaceLimits(ctx, &ownsandv1.ReplaceDeviceLimitsRequest{
		OrganizationId: s.orgID, DeviceId: s.deviceID, Limits: preserve, PreserveVcpuOvercommit: true,
	})
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("api key: %v", err)
	}
	t.Run("CLI keeps percentage committed by a concurrent writer", func(t *testing.T) {
		checkCLIPreservesConcurrentOvercommit(t, s)
	})
}

func checkCLIPreservesConcurrentOvercommit(t *testing.T, s *stack) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	api, err := url.Parse(s.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(api)
	var mu sync.Mutex
	var calls []string
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		mu.Unlock()
		forward.ServeHTTP(w, r)
	}))
	proxy.Config.Protocols = new(http.Protocols)
	proxy.Config.Protocols.SetUnencryptedHTTP2(true)
	proxy.Start()
	defer proxy.Close()

	// Supply the same short-lived fake identity that the harness uses for
	// SDK requests, via the CLI's local credential store.
	configDir := t.TempDir()
	credentials, err := json.Marshal(map[string]any{
		"version": 1, "session_id": "e2e", "logto_endpoint": "https://logto.invalid", "app_id": "e2e",
		"resources": []string{"https://ownsand.api.delino.io"}, "refresh_token": "unused",
		"access_tokens": map[string]any{"https://ownsand.api.delino.io": map[string]any{
			"token": s.userToken(), "expiry": time.Now().Add(5 * time.Minute),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "credentials.json"), credentials, 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--output", "json", "device", "set-limits", s.deviceID, "--vcpu", "2", "--memory", "1000", "--disk", "10"}
	cli := func(ctx context.Context, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, filepath.Join(s.bins, "delino"), append([]string{"ownsand"}, args...)...)
		cmd.Env = append(os.Environ(), "OWNSAND_API_URL="+proxy.URL, "OWNSAND_API_KEY=", "OWNSAND_ORG="+s.orgID,
			"DELINO_CONFIG_DIR="+configDir, "OWNSAND_TRANSPORT=auto", "DELINO_LOGTO_ENDPOINT=", "DELINO_LOGTO_APP_ID=", "NO_COLOR=1")
		return cmd
	}
	if out, err := cli(ctx, append(slices.Clone(args), "--vcpu-overcommit", "100")...).CombinedOutput(); err != nil {
		t.Fatalf("explicit replacement: %v: %s", err, out)
	}
	mu.Lock()
	calls = nil
	mu.Unlock()
	blocker, err := connectTestDatabase(ctx, s.databaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer boundedClose(t, blocker, databaseCleanupBound)
	observer, err := connectTestDatabase(ctx, s.databaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer boundedClose(t, observer, databaseCleanupBound)
	countWrites := func() (int, int) {
		t.Helper()
		var configs, audits int
		if err := observer.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM control_events WHERE kind = $1 AND organization_id = $2 AND device_id = $3),
			       (SELECT count(*) FROM audit_events WHERE action = $4 AND organization_id = $2 AND target_id = $3::uuid::text)`,
			events.KindDeviceConfigChanged, s.orgID, s.deviceID, ownsandv1.AuditAction_AUDIT_ACTION_DEVICE_LIMITS_CHANGED).Scan(&configs, &audits); err != nil {
			t.Fatal(err)
		}
		return configs, audits
	}
	baseConfigs, baseAudits := countWrites()

	tx, err := blocker.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The scenario context may already have ended, and a database that does
	// not answer must not hold the later cleanup, so the rollback has its own
	// bound. A committed transaction makes no query here.
	defer boundedRollback(t, tx, databaseCleanupBound)
	tag, err := tx.Exec(ctx, `UPDATE devices SET vcpu_overcommit_percent = 200
		WHERE organization_id = $1 AND device_id = $2 AND vcpu_overcommit_percent = 100`, s.orgID, s.deviceID)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("change 100%% to 200%%: %s, %v", tag, err)
	}
	cmd := cli(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	cliDone := make(chan error, 1)
	go func() { cliDone <- cmd.Wait() }()

	if err := pollPhase(ctx, 10*time.Millisecond, func(ctx context.Context) (bool, error) {
		select {
		case err := <-cliDone:
			return false, fmt.Errorf("CLI exited before waiting for the row lock: %v: %s", err, stderr.String())
		default:
		}
		var waiting bool
		err := observer.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE datname = current_database()
			AND $1 = ANY(pg_blocking_pids(pid))
			AND query LIKE 'SELECT vcpu_overcommit_percent FROM devices%')`, blocker.PgConn().PID()).Scan(&waiting)
		return waiting, err
	}); err != nil {
		t.Fatal(err)
	}
	t.Log("observed the preservation read waiting on the concurrent writer")
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-cliDone; err != nil {
		t.Fatalf("preservation CLI: %v: %s", err, stderr.String())
	}
	mu.Lock()
	recorded := slices.Clone(calls)
	mu.Unlock()
	if !slices.Equal(recorded, []string{ownsandv1connect.DeviceServiceReplaceDeviceLimitsProcedure}) {
		t.Fatalf("CLI requests: %v", recorded)
	}
	want := &ownsandv1.DeviceLimits{VcpuCount: 2, MemoryMib: 1000, DiskGib: 10, VcpuOvercommitPercent: 200}
	var printed ownsandv1.Device
	if err := protojson.Unmarshal(stdout.Bytes(), &printed); err != nil {
		t.Fatalf("decode CLI output: %v: %s", err, stdout.String())
	}
	if !proto.Equal(printed.GetLimits(), want) || printed.GetEffectiveVcpuLimitCount() != 4 {
		t.Fatalf("CLI result: %v", &printed)
	}
	got, err := s.userClient(ownsand.TransportAuto).Devices().Get(ctx, &ownsandv1.GetDeviceRequest{OrganizationId: s.orgID, DeviceId: s.deviceID})
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got.GetDevice().GetLimits(), want) || got.GetDevice().GetEffectiveVcpuLimitCount() != 4 {
		t.Fatalf("stored limits: %v", got.GetDevice())
	}
	if configs, audits := countWrites(); configs != baseConfigs+1 || audits != baseAudits+1 {
		t.Fatalf("preservation wrote %d configuration events and %d audits", configs-baseConfigs, audits-baseAudits)
	}
	t.Log("CLI made one replacement call, returned and saved 200% with 4 effective vCPUs, and wrote one configuration event and one audit")
}
