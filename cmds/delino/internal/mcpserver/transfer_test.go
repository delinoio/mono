// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func newTransferRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	// Git setup and the SDK's Git subprocesses share the test environment.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_PARAMETERS", "")

	repo := t.TempDir()
	// Variables such as GIT_DIR, GIT_WORK_TREE and GIT_INDEX_FILE (set by Git
	// hooks and worktree tools) would redirect setup and the SDK's Git
	// subprocesses to another repository.
	listCmd := exec.Command("git", "-C", repo, "rev-parse", "--local-env-vars")
	listed, err := listCmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse --local-env-vars: %v", err)
	}
	for _, name := range strings.Fields(string(listed)) {
		if _, set := os.LookupEnv(name); set {
			// Register restoration with testing.T before unsetting the variable.
			t.Setenv(name, "")
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", "--template=")
	// Git can read the default XDG ignore file without a global config.
	run("config", "--local", "core.excludesFile", os.DevNull)
	return repo
}

func TestSyncAndDownloadThroughTransferStatus(t *testing.T) {
	needPOSIX(t)
	repo := newTransferRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "main.c"), []byte("int main(){}"), 0o644); err != nil {
		t.Fatal(err)
	}
	type transferGate struct {
		arrived chan struct{}
		release <-chan struct{}
	}
	var activeGate atomic.Pointer[transferGate]
	transport := toolDeadlineTransport(func(req *http.Request) (*http.Response, error) {
		// Both SDK transfers look up the running session before moving any files.
		if gate := activeGate.Load(); gate != nil && req.URL.Path == sandrunv1connect.DevSessionServiceGetDevSessionProcedure {
			select {
			case gate.arrived <- struct{}{}:
			default:
			}
			select {
			case <-gate.release:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	var h *harness
	h = newHarness(t, Config{WorkDir: repo, Client: func(context.Context) (*sandrun.Client, error) {
		return sandrun.New(sandrun.Options{BaseURL: h.srv.URL, APIKey: h.srv.APIKey,
			HTTPClient: &http.Client{Transport: transport}})
	}})
	id := h.running()

	runTransfer := func(kind string, args map[string]any) transferResult {
		t.Helper()
		paused, resume := context.WithCancel(t.Context())
		defer resume()
		gate := &transferGate{arrived: make(chan struct{}, 1), release: paused.Done()}
		activeGate.Store(gate)
		defer activeGate.Store(nil)

		startCtx, cancelStart := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancelStart()
		var initial transferResult
		text, isErr := h.callContext(startCtx, kind, args, &initial)
		if isErr || initial.TransferID == "" || initial.Kind != kind || !initial.Running ||
			initial.Progress == nil || initial.Sync != nil || initial.Download != nil {
			t.Fatalf("%s start = %q %+v, want a running transfer with progress only", kind, text, initial)
		}
		select {
		case <-gate.arrived:
		case <-startCtx.Done():
			t.Fatalf("%s did not reach GetDevSession: %v", kind, startCtx.Err())
		}
		resume()

		statusCtx, cancelStatus := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancelStatus()
		var terminal transferResult
		text, isErr = h.callContext(statusCtx, "transfer_status", map[string]any{"transfer_id": initial.TransferID}, &terminal)
		if isErr || terminal.TransferID != initial.TransferID || terminal.Kind != kind || terminal.Running || terminal.Progress != nil {
			t.Fatalf("%s transfer_status = %q %+v, want the terminal result for %s", kind, text, terminal, initial.TransferID)
		}
		return terminal
	}

	synced := runTransfer("sync", map[string]any{"session_id": id, "wait_seconds": 0})
	if synced.Sync == nil || synced.Sync.Uploaded != 1 || synced.Download != nil {
		t.Fatalf("sync result = %+v, want one uploaded file", synced)
	}
	if b, err := os.ReadFile(filepath.Join(h.ws, "main.c")); err != nil || string(b) != "int main(){}" {
		t.Fatal("the sync did not copy the file")
	}

	if err := os.WriteFile(filepath.Join(h.ws, "a.out"), []byte("built"), 0o755); err != nil {
		t.Fatal(err)
	}
	downloaded := runTransfer("download", map[string]any{
		"session_id": id, "guest_path": "a.out", "local_path": "out/a.out", "wait_seconds": 0,
	})
	localPath := filepath.Join(repo, "out/a.out")
	if downloaded.Download == nil || downloaded.Download.Files != 1 || downloaded.Download.LocalPath != localPath || downloaded.Sync != nil {
		t.Fatalf("download result = %+v, want one file at %s", downloaded, localPath)
	}
	if b, err := os.ReadFile(localPath); err != nil || string(b) != "built" {
		t.Fatalf("downloaded file = %q, err = %v, want %q", b, err, "built")
	}
	if text, isErr := h.call("transfer_status", map[string]any{"transfer_id": "missing"}, nil); !isErr || !strings.HasPrefix(text, "not_found") {
		t.Fatalf("unknown transfer = %q", text)
	}

	// A failed transfer reports its error with the Connect code.
	h.srv.SetSessionState(id, sandrunv1.RequestState_REQUEST_STATE_STARTING)
	if text, isErr := h.call("sync", map[string]any{"session_id": id}, nil); !isErr || !strings.HasPrefix(text, "failed_precondition") {
		t.Fatalf("sync of a starting session = %q", text)
	}
	h.srv.SetSessionState(id, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	var recovered transferResult
	if text, isErr := h.call("sync", map[string]any{"session_id": id}, &recovered); isErr || recovered.Sync == nil {
		t.Fatalf("sync after a failed transfer = %q %+v, want a completed sync", text, recovered)
	}
}

func TestAwaitTransferStopsOnServerCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{})
		pending := &transfer{id: "pending", done: make(chan struct{})}
		result := make(chan error, 1)
		start := time.Now()
		go func() {
			_, _, err := s.awaitTransfer(t.Context(), pending, MaxWait)
			result <- err
		}()

		synctest.Wait()
		s.Close()
		if err := <-result; err == nil || !strings.HasPrefix(err.Error(), "canceled:") {
			t.Fatalf("awaitTransfer error = %v, want canceled", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("awaitTransfer took %v, want immediate cancellation", elapsed)
		}
	})
}

func TestTransferStatusWhileSyncUploads(t *testing.T) {
	needPOSIX(t)
	repo := newTransferRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), bytes.Repeat([]byte("a"), sandrun.ChunkSize+1), 0o644); err != nil {
		t.Fatal(err)
	}

	secondWrite := make(chan struct{})
	paused, resume := context.WithCancel(t.Context())
	defer resume()
	var writes atomic.Int32
	transport := toolDeadlineTransport(func(req *http.Request) (*http.Response, error) {
		// At the second write, the SDK has reported the first archive chunk.
		if req.URL.Path == sandrunv1connect.DevSessionServiceWriteDevSessionFileProcedure && writes.Add(1) == 2 {
			close(secondWrite)
			select {
			case <-paused.Done():
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	var h *harness
	h = newHarness(t, Config{WorkDir: repo, Client: func(context.Context) (*sandrun.Client, error) {
		return sandrun.New(sandrun.Options{BaseURL: h.srv.URL, APIKey: h.srv.APIKey,
			HTTPClient: &http.Client{Transport: transport}})
	}})
	id := h.running()
	var transfer transferResult
	if text, isErr := h.call("sync", map[string]any{"session_id": id, "wait_seconds": 0}, &transfer); isErr || !transfer.Running || transfer.TransferID == "" {
		t.Fatalf("sync = %q %+v", text, transfer)
	}
	select {
	case <-secondWrite:
	case <-time.After(5 * time.Second):
		t.Fatal("sync did not reach its second archive chunk")
	}

	var status struct {
		Running  bool                       `json:"running"`
		Progress map[string]json.RawMessage `json:"progress"`
	}
	args := map[string]any{"transfer_id": transfer.TransferID, "wait_seconds": 0}
	if text, isErr := h.call("transfer_status", args, &status); isErr || !status.Running {
		t.Fatalf("transfer_status = %q %+v", text, status)
	}
	if string(status.Progress["phase"]) != `"uploading"` || string(status.Progress["bytes_done"]) != strconv.Itoa(sandrun.ChunkSize) {
		t.Fatalf("upload progress = %s", status.Progress)
	}
	if _, ok := status.Progress["bytes_total"]; ok {
		t.Fatalf("upload progress has bytes_total: %s", status.Progress)
	}
	resume()
	if text, isErr := h.call("transfer_status", map[string]any{"transfer_id": transfer.TransferID}, &transfer); isErr || transfer.Running || transfer.Sync == nil || transfer.Sync.Uploaded != 1 {
		t.Fatalf("completed transfer_status = %q %+v", text, transfer)
	}
}
