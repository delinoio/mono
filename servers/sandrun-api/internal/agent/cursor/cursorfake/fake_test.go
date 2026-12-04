// SPDX-License-Identifier: FSL-1.1-ALv2

package cursorfake_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
)

func TestReleasedClaimRequeuesOnlyUnstartedDemand(t *testing.T) {
	t.Parallel()

	t.Run("release_and_reclaim", func(t *testing.T) {
		f := cursorfake.New(t, "test-key", "test-pool")
		original := f.AddRequest("bc-release", false)
		claimRequest(t, f, original.ID, "worker-1")
		expectPending(t, f)

		// A release that stamps a new time must differ from the original demand.
		time.Sleep(time.Until(time.UnixMilli(original.CreatedAtMs + 1)))
		path := "/claims/" + original.ID + "/release"
		callFake(t, f, http.MethodPost, path, "", http.StatusOK, nil)
		if worker, held := f.Claim(original.ID); held {
			t.Fatalf("claim still held by %q after release", worker)
		}
		callFake(t, f, http.MethodPost, path, "", http.StatusNotFound, nil)
		expectPending(t, f, original)

		claimRequest(t, f, original.ID, "worker-2")
		if worker, held := f.Claim(original.ID); !held || worker != "worker-2" {
			t.Fatalf("claim after reclaim = (%q, %t), want worker-2", worker, held)
		}
		expectPending(t, f)
	})

	t.Run("fail_ends_waiting_turn", func(t *testing.T) {
		f := cursorfake.New(t, "test-key", "test-pool")
		original := f.AddRequest("bc-fail", false)
		claimRequest(t, f, original.ID, "worker-1")

		callFake(t, f, http.MethodPost, "/claims/"+original.ID+"/fail", `{"message":"runner unavailable"}`, http.StatusOK, nil)
		if worker, held := f.Claim(original.ID); held {
			t.Fatalf("claim still held by %q after fail", worker)
		}
		expectPending(t, f)
	})

	t.Run("release_after_connect", func(t *testing.T) {
		f := cursorfake.New(t, "test-key", "test-pool")
		original := f.AddRequest("bc-connected", false)
		claimRequest(t, f, original.ID, "worker-1")
		f.Connect("worker-1")

		// A connected worker that serves no turn is listed but not in use.
		status := workerStatus(t, f, "worker-1")
		if len(status.Workers) != 1 || status.Workers[0].IsInUse || status.Workers[0].ConnectedAtMs == 0 {
			t.Fatalf("connected idle worker status = %+v, want listed and not in use", status)
		}

		callFake(t, f, http.MethodPost, "/claims/"+original.ID+"/release", "", http.StatusOK, nil)
		if worker, held := f.Claim(original.ID); held {
			t.Fatalf("claim still held by %q after release", worker)
		}
		expectPending(t, f)
	})

	t.Run("release_of_in_use_worker_is_rejected", func(t *testing.T) {
		f := cursorfake.New(t, "test-key", "test-pool")
		original := f.AddRequest("bc-in-use", false)
		claimRequest(t, f, original.ID, "worker-1")
		f.Connect("worker-1")
		f.SetWorkerInUse("worker-1", true)

		status := workerStatus(t, f, "worker-1")
		if len(status.Workers) != 1 || !status.Workers[0].IsInUse {
			t.Fatalf("in-use worker status = %+v, want listed and in use", status)
		}

		path := "/claims/" + original.ID + "/release"
		var rejection struct {
			Error string `json:"error"`
		}
		callFake(t, f, http.MethodPost, path, "", http.StatusBadRequest, &rejection)
		if rejection.Error != "Worker in use" {
			t.Fatalf("release error = %q, want %q", rejection.Error, "Worker in use")
		}
		if worker, held := f.Claim(original.ID); !held || worker != "worker-1" {
			t.Fatalf("claim after rejected release = (%q, %t), want worker-1", worker, held)
		}
		expectPending(t, f)

		f.SetWorkerInUse("worker-1", false)
		status = workerStatus(t, f, "worker-1")
		if len(status.Workers) != 1 || status.Workers[0].IsInUse {
			t.Fatalf("idle worker status = %+v, want listed and not in use", status)
		}
		callFake(t, f, http.MethodPost, path, "", http.StatusOK, nil)
		if worker, held := f.Claim(original.ID); held {
			t.Fatalf("claim still held by %q after release", worker)
		}
		// The worker stays connected, so the released request is not re-queued.
		expectPending(t, f)
		if got := f.Released(original.ID); got != 1 {
			t.Fatalf("releases = %d, want 1", got)
		}
	})

	t.Run("release_after_transient_failure", func(t *testing.T) {
		f := cursorfake.New(t, "test-key", "test-pool")
		original := f.AddRequest("bc-retry-release", false)
		claimRequest(t, f, original.ID, "worker-1")

		path := "/claims/" + original.ID + "/release"
		f.FailClaimCalls(true)
		callFake(t, f, http.MethodPost, path, "", http.StatusServiceUnavailable, nil)
		if worker, held := f.Claim(original.ID); !held || worker != "worker-1" {
			t.Fatalf("claim after failed release = (%q, %t), want worker-1", worker, held)
		}
		expectPending(t, f)

		f.FailClaimCalls(false)
		callFake(t, f, http.MethodPost, path, "", http.StatusOK, nil)
		expectPending(t, f, original)
	})
}

type workerStatusResponse struct {
	Workers []struct {
		WorkerID      string `json:"workerId"`
		ConnectedAtMs int64  `json:"connectedAtMs"`
		IsInUse       bool   `json:"isInUse"`
	} `json:"workers"`
}

func workerStatus(t *testing.T, f *cursorfake.Fake, workerIDs string) workerStatusResponse {
	t.Helper()
	var status workerStatusResponse
	callFake(t, f, http.MethodGet, "?workerIds="+workerIDs, "", http.StatusOK, &status)
	return status
}

func claimRequest(t *testing.T, f *cursorfake.Fake, id, workerID string) {
	t.Helper()
	body := fmt.Sprintf(`{"id":%q,"workerId":%q}`, id, workerID)
	callFake(t, f, http.MethodPost, "/claim", body, http.StatusOK, nil)
}

func expectPending(t *testing.T, f *cursorfake.Fake, want ...cursorfake.Request) {
	t.Helper()
	var page cursorfake.Page
	callFake(t, f, http.MethodGet, "/pending-requests?pool="+f.Pool, "", http.StatusOK, &page)
	if !slices.Equal(page.Requests, want) {
		t.Fatalf("pending requests = %+v, want %+v", page.Requests, want)
	}
	t.Logf("pending requests = %+v", page.Requests)
}

func callFake(t *testing.T, f *cursorfake.Fake, method, path, body string, wantStatus int, result any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, f.Server.URL+"/v0/private-workers"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth(f.Key, "")
	resp, err := f.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != wantStatus {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, resp.StatusCode, wantStatus, body)
	}
	t.Logf("%s %s returned %d", method, path, resp.StatusCode)
	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			t.Fatalf("decode %s %s: %v", method, path, err)
		}
	}
}

func TestScriptPagesCopiesRequestsAtRegistration(t *testing.T) {
	t.Parallel()
	f := cursorfake.New(t, "test-key", "test-pool")
	original := []cursorfake.Request{{ID: "req-1", CreatedAtMs: 1}}
	f.ScriptPages(
		cursorfake.Page{Requests: original, NextPageToken: "next", StreamCursor: "c1"},
		cursorfake.Page{StreamCursor: "c2"},
		cursorfake.Page{Requests: []cursorfake.Request{}, StreamCursor: "c3"},
	)
	original[0] = cursorfake.Request{ID: "mutated", CreatedAtMs: 99}

	var first cursorfake.Page
	callFake(t, f, http.MethodGet, "/pending-requests?pool="+f.Pool, "", http.StatusOK, &first)
	if want := []cursorfake.Request{{ID: "req-1", CreatedAtMs: 1}}; !slices.Equal(first.Requests, want) {
		t.Fatalf("first page requests = %+v, want %+v", first.Requests, want)
	}

	for _, want := range []string{"null", "[]"} {
		var raw map[string]json.RawMessage
		callFake(t, f, http.MethodGet, "/pending-requests?pool="+f.Pool, "", http.StatusOK, &raw)
		if got := string(raw["requests"]); got != want {
			t.Fatalf("requests = %s, want %s", got, want)
		}
	}
}
