// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestPauseResumeRecordFailureHidesStatePath(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"pause_sandbox", "resume_sandbox"} {
		t.Run(kind, func(t *testing.T) {
			cp := testcp.New(t)
			// State acknowledgments can rewrite the sandbox record between
			// removing the file and creating the directory that blocks the save.
			cp.SetAck(true, false)
			st, id := enrollDevice(t, cp)
			var logs syncBuffer
			h := startWith(t, cp, st, id, func(o *Options) {
				o.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
			})
			h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
			sandboxID, _ := uuidv7.NewString()
			if result := h.command(createCommand(sandboxID)); result.GetError() != nil {
				t.Fatalf("create sandbox: %v", result.GetError())
			}

			pause := &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{
				PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID},
			}}
			cmd := pause
			if kind == "resume_sandbox" {
				if result := h.command(pause); result.GetError() != nil {
					t.Fatalf("prepare paused sandbox: %v", result.GetError())
				}
				cmd = &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ResumeSandbox{
					ResumeSandbox: &ownsandv1.ResumeSandboxCommand{SandboxId: sandboxID},
				}}
			}

			// Replacing the record with a directory fails the final rename
			// while leaving revision persistence in agent.json available.
			recordPath := st.Path(store.SandboxesDir, sandboxID+".json")
			if err := os.Remove(recordPath); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(recordPath, 0o700); err != nil {
				t.Fatal(err)
			}
			result := h.command(cmd)
			checkCommandFailure(t, result, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent command failed")
			for line := range strings.SplitSeq(logs.String(), "\n") {
				if strings.Contains(line, `"msg":"command failed"`) && strings.Contains(line, `"command":"`+kind+`"`) &&
					strings.Contains(line, `"command_id":"`+cmd.GetCommandId()+`"`) && strings.Contains(line, recordPath) {
					return
				}
			}
			t.Error("command failure log lacks the command identity or local record path")
		})
	}
}

func TestUpdateDownloadFailureHidesURLCredentials(t *testing.T) {
	t.Parallel()
	const redirect = "https://redirect-user:redirect-pass@release.invalid/%zz?token=redirect-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", redirect)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(server.Close)
	manifestURL := strings.Replace(server.URL, "http://", "http://manifest-user:manifest-pass@", 1) + "/manifest?token=manifest-secret"
	for _, tc := range []struct {
		name, manifestURL, cause string
	}{
		{"invalid initial URL", strings.Replace(manifestURL, "/manifest?", "/%zz?", 1), "invalid download URL"},
		{"invalid redirect URL", manifestURL, "invalid download redirect location"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := testcp.New(t)
			st, id := enrollDevice(t, cp)
			var logs syncBuffer
			h := startWith(t, cp, st, id, func(o *Options) {
				o.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
				o.Update.ManifestURL = tc.manifestURL
			})
			h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
			cmd := &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_UpdateAgent{
				UpdateAgent: &ownsandv1.UpdateAgentCommand{TargetVersion: "1.1.0"},
			}}
			result := h.command(cmd)
			checkCommandFailure(t, result, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent command failed")
			output := logs.String()
			for _, secret := range []string{"manifest-user", "manifest-pass", "manifest-secret", "redirect-user", "redirect-pass", "redirect-secret"} {
				if strings.Contains(result.GetError().GetMessage(), secret) || strings.Contains(output, secret) {
					t.Errorf("an update command result or log contains %q", secret)
				}
			}
			if !strings.Contains(output, "download manifest: "+tc.cause) {
				t.Errorf("update log lacks the manifest download cause %q", tc.cause)
			}
		})
	}
}

func TestUnsupportedCreateKeepsCommandError(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	h := start(t, cp, st, id)
	h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
	sandboxID, _ := uuidv7.NewString()
	cmd := createCommand(sandboxID)
	cmd.GetCreateSandbox().GuestOs = ownsandv1.GuestOs_GUEST_OS_WINDOWS
	checkCommandFailure(t, h.command(cmd), ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox VM could not start")
}

func checkCommandFailure(t *testing.T, result *ownsandv1.AgentCommandResult, code ownsandv1.ErrorCode, message string) {
	t.Helper()
	if detail := result.GetError(); detail.GetCode() != code || detail.GetMessage() != message {
		t.Errorf("command error = %v, want %v with %q", detail, code, message)
	}
}
