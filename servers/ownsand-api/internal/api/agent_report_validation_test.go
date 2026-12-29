// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func assertAgentReportWarnings(t *testing.T, logs, deviceID string, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		switch record["msg"] {
		case "agent_envelope_failed", "internal_error":
			t.Fatalf("unexpected log event %s", record["msg"])
		case "agent_report_field_rejected":
			field, fieldOK := record["field"].(string)
			reason, reasonOK := record["reason"].(string)
			// The JSON handler adds time, level and msg. The warning
			// must carry only the device ID, field and reason.
			if record["device_id"] != deviceID || record["level"] != "WARN" || !fieldOK || !reasonOK || len(record) != 6 {
				t.Fatal("warning has unexpected attributes")
			}
			if _, exists := got[field]; exists {
				t.Fatalf("duplicate warning for %s", field)
			}
			got[field] = reason
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("rejected fields = %v, want %v", got, want)
	}
	if strings.Contains(logs, "SQLSTATE 22021") {
		t.Fatal("a rejected field reached the database")
	}
}

func TestCapabilityReportRejectsInvalidAgentVersion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reason, version string
	}{
		{reason: "nul", version: "fixture\x00version"},
		{reason: "too_long", version: strings.Repeat("é", 33)},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			env := testenv.New(t)
			org := env.NewOrg("alice")
			dev, agent := setupAgent(t, env, org, nil)
			var enrolledVersion string
			if err := env.DB.Pool.QueryRow(t.Context(),
				"UPDATE devices SET host_os = $2, arch = $3 WHERE device_id = $1 RETURNING agent_version",
				dev.ID, int16(ownsandv1.HostOs_HOST_OS_MACOS), int16(ownsandv1.Arch_ARCH_ARM64)).Scan(&enrolledVersion); err != nil {
				t.Fatal(err)
			}
			if _, err := env.DB.Pool.Exec(t.Context(), "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false)"); err != nil {
				t.Fatal(err)
			}

			agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: &ownsandv1.CapabilityReport{
				HostOs: ownsandv1.HostOs_HOST_OS_LINUX, Arch: ownsandv1.Arch_ARCH_AMD64,
				AgentVersion: tc.version, Capabilities: &ownsandv1.DeviceCapabilities{LogicalCpuCount: 12},
			}}})
			agent.WaitFor("update command for the reported platform", func(e *ownsandv1.AgentEnvelope) bool {
				return e.GetCommand().GetUpdateAgent().GetTargetVersion() == "1.1.0"
			})
			agent.Heartbeat(41)
			waitHeartbeatAck(agent, 41)

			var version string
			var os, arch int16
			var capsBytes []byte
			if err := env.DB.Pool.QueryRow(t.Context(), "SELECT agent_version, host_os, arch, capabilities FROM devices WHERE device_id = $1", dev.ID).
				Scan(&version, &os, &arch, &capsBytes); err != nil {
				t.Fatal(err)
			}
			var caps ownsandv1.DeviceCapabilities
			if err := proto.Unmarshal(capsBytes, &caps); err != nil {
				t.Fatal(err)
			}
			if version != enrolledVersion || ownsandv1.HostOs(os) != ownsandv1.HostOs_HOST_OS_LINUX ||
				ownsandv1.Arch(arch) != ownsandv1.Arch_ARCH_AMD64 || caps.GetLogicalCpuCount() != 12 {
				t.Fatal("capability report did not preserve the version and apply the valid fields")
			}
			assertAgentReportWarnings(t, env.Logs.String(), dev.ID, map[string]string{"agent_version": tc.reason})
		})
	}
}

func TestCapabilityReportRejectsUndefinedEnums(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	report := func(seq uint64, os ownsandv1.HostOs, arch ownsandv1.Arch, version string) {
		t.Helper()
		agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: &ownsandv1.CapabilityReport{
			HostOs: os, Arch: arch, AgentVersion: version, Capabilities: testenv.DefaultLinuxCapabilities(),
		}}})
		// The ack follows processing of the preceding report on this channel.
		agent.Heartbeat(seq)
		waitHeartbeatAck(agent, seq)
		var gotOS, gotArch int16
		var gotVersion string
		if err := env.DB.Pool.QueryRow(t.Context(), "SELECT host_os, arch, agent_version FROM devices WHERE device_id = $1", dev.ID).
			Scan(&gotOS, &gotArch, &gotVersion); err != nil {
			t.Fatal(err)
		}
		if ownsandv1.HostOs(gotOS) != ownsandv1.HostOs_HOST_OS_LINUX ||
			ownsandv1.Arch(gotArch) != ownsandv1.Arch_ARCH_AMD64 || gotVersion != "1.0.3" {
			t.Fatal("capability report changed the stored platform or lost the valid version")
		}
	}
	warnings := map[string]string{"host_os": "undefined_enum", "arch": "undefined_enum"}
	report(41, ownsandv1.HostOs(99), ownsandv1.Arch(65538), "1.0.3")
	assertAgentReportWarnings(t, env.Logs.String(), dev.ID, warnings)
	report(42, ownsandv1.HostOs_HOST_OS_UNSPECIFIED, ownsandv1.Arch_ARCH_UNSPECIFIED, "")
	assertAgentReportWarnings(t, env.Logs.String(), dev.ID, warnings)
	resp, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.Msg.GetSandbox().GetHostOs(); got != ownsandv1.HostOs_HOST_OS_LINUX {
		t.Fatalf("sandbox host OS = %v, want Linux", got)
	}
}

func TestHeartbeatRejectsInvalidFields(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	const pending = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE
	const upToDate = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE

	var seq uint64
	send := func(state ownsandv1.AgentUpdateState, target string, wantState ownsandv1.AgentUpdateState, wantTarget string, wantSince time.Time) {
		t.Helper()
		seq++
		agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{
			Sequence: seq, UpdateState: state, UpdateTargetVersion: target,
		}}})
		waitHeartbeatAck(agent, seq)
		testenv.Eventually(t, "heartbeat persisted", func() bool {
			var seen time.Time
			var storedState int16
			var storedTarget string
			var since *time.Time
			if err := env.DB.Pool.QueryRow(t.Context(), "SELECT last_seen_time, update_state, update_target_version, pending_idle_since FROM devices WHERE device_id = $1", dev.ID).
				Scan(&seen, &storedState, &storedTarget, &since); err != nil {
				t.Fatal(err)
			}
			sinceMatches := (since == nil && wantSince.IsZero()) || (since != nil && since.Equal(wantSince))
			return seen.Equal(env.Clock.Now()) && ownsandv1.AgentUpdateState(storedState) == wantState && storedTarget == wantTarget && sinceMatches
		})
		env.Clock.Advance(time.Second)
	}

	env.Clock.Advance(time.Second)
	started := env.Clock.Now()
	send(pending, "1.2.3", pending, "1.2.3", started)
	badState := ownsandv1.AgentUpdateState(65538)
	send(badState, "fixture\x00target", pending, "1.2.3", started)
	assertAgentReportWarnings(t, env.Logs.String(), dev.ID, map[string]string{"update_state": "undefined_enum", "update_target_version": "nul"})

	logMark := len(env.Logs.String())
	send(ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UNSPECIFIED, "1.2.4", pending, "1.2.4", started)
	assertAgentReportWarnings(t, env.Logs.String()[logMark:], dev.ID, map[string]string{"update_state": "undefined_enum"})

	logMark = len(env.Logs.String())
	send(upToDate, strings.Repeat("x", 65), upToDate, "1.2.4", time.Time{})
	assertAgentReportWarnings(t, env.Logs.String()[logMark:], dev.ID, map[string]string{"update_target_version": "too_long"})
	logMark = len(env.Logs.String())
	send(upToDate, "", upToDate, "", time.Time{})
	assertAgentReportWarnings(t, env.Logs.String()[logMark:], dev.ID, nil)
}

func TestSandboxUpdateRejectsUndefinedEndReasonAndRestorePath(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		state     ownsandv1.SandboxState
		endReason int32
		restore   int32
	}{
		{name: "undefined end reason", state: ownsandv1.SandboxState_SANDBOX_STATE_DELETED, endReason: 99},
		{name: "wrapping end reason", state: ownsandv1.SandboxState_SANDBOX_STATE_DELETED, endReason: 65537},
		{name: "undefined restore path", state: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, restore: 99},
		{name: "defined end reason", state: ownsandv1.SandboxState_SANDBOX_STATE_DELETED, endReason: int32(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, _, _, agent, id := setupDeleteRetry(t)
			if tc.name == "undefined restore path" {
				if _, err := env.DB.Pool.Exec(t.Context(), "UPDATE sandboxes SET restore_path = $2 WHERE sandbox_id = $1", id,
					int16(ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE)); err != nil {
					t.Fatal(err)
				}
			}

			entry := agent.SetSandbox(id, tc.state, ownsandv1.SandboxEndReason(tc.endReason))
			entry.RestorePath = ownsandv1.SandboxRestorePath(tc.restore)
			logMark := len(env.Logs.String())
			agent.SendUpdate(entry)
			agent.WaitFor("sandbox update acknowledgement", func(e *ownsandv1.AgentEnvelope) bool {
				ack := e.GetStateAck().GetSandboxUpdate()
				return ack.GetSandboxId() == id && ack.GetRevision().GetEpoch() == entry.GetRevision().GetEpoch() &&
					ack.GetRevision().GetCounter() == entry.GetRevision().GetCounter()
			})

			var state, endReason int16
			var restorePath *int16
			if err := env.DB.Pool.QueryRow(t.Context(), "SELECT agent_state, COALESCE(end_reason, 0), restore_path FROM sandboxes WHERE sandbox_id = $1", id).
				Scan(&state, &endReason, &restorePath); err != nil {
				t.Fatal(err)
			}
			if ownsandv1.SandboxState(state) != tc.state {
				t.Fatalf("stored state = %v, want %v", ownsandv1.SandboxState(state), tc.state)
			}
			wantReason := tc.endReason
			if tc.name == "undefined end reason" || tc.name == "wrapping end reason" {
				wantReason = int32(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)
			}
			if int32(endReason) != wantReason {
				t.Fatalf("stored end reason = %d, want %d", endReason, wantReason)
			}
			if tc.name == "undefined end reason" || tc.name == "wrapping end reason" || tc.name == "defined end reason" {
				var auditReason int16
				if err := env.DB.Pool.QueryRow(t.Context(), "SELECT end_reason FROM audit_events WHERE target_id = $1 AND end_reason IS NOT NULL", id).Scan(&auditReason); err != nil {
					t.Fatal(err)
				}
				if auditReason != endReason {
					t.Fatalf("audit end reason = %d, want %d", auditReason, endReason)
				}
			}
			if tc.name == "undefined restore path" {
				if restorePath == nil {
					t.Fatal("stored restore path is NULL, want MEMORY_STATE")
				}
				if *restorePath != int16(ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE) {
					t.Fatalf("stored restore path = %d, want MEMORY_STATE", *restorePath)
				}
			}
			wantWarnings := map[string]string(nil)
			if tc.name == "undefined end reason" || tc.name == "wrapping end reason" {
				wantWarnings = map[string]string{"end_reason": "undefined_enum"}
			} else if tc.name == "undefined restore path" {
				wantWarnings = map[string]string{"restore_path": "undefined_enum"}
			}
			assertAgentReportWarnings(t, env.Logs.String()[logMark:], agent.Device.ID, wantWarnings)
		})
	}
}
