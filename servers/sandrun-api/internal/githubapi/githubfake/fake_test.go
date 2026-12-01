// SPDX-License-Identifier: FSL-1.1-ALv2

package githubfake_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi/githubfake"
)

func TestListFailedDeliveriesIncludesFinalRedirect(t *testing.T) {
	t.Parallel()
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-GitHub-Event") {
		case "redirect_fixture":
			w.WriteHeader(http.StatusFound)
		case "success_fixture":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(receiver.Close)

	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	fake.Target, fake.TargetClient = receiver.URL, receiver.Client()
	redirectGUID, status := fake.Send("redirect_fixture", nil)
	if status != http.StatusFound {
		t.Fatalf("redirect receiver status = %d, want 302", status)
	}
	successGUID, status := fake.Send("success_fixture", nil)
	if status != http.StatusNoContent {
		t.Fatalf("success receiver status = %d, want 204", status)
	}

	client := githubapi.New(fake.Config(), fake.Server.Client(), slog.New(slog.DiscardHandler), nil)
	token, err := client.AppJWT()
	if err != nil {
		t.Fatal(err)
	}

	list := func(query string) []githubapi.Delivery {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fake.Server.URL+"/app/hook/deliveries"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := fake.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list %q returned HTTP %d", query, resp.StatusCode)
		}
		var deliveries []githubapi.Delivery
		if err := json.NewDecoder(resp.Body).Decode(&deliveries); err != nil {
			t.Fatal(err)
		}
		return deliveries
	}

	if got := list(""); len(got) != 2 ||
		got[0].GUID != successGUID || !got[0].Succeeded() ||
		got[1].GUID != redirectGUID || got[1].Succeeded() {
		t.Fatalf("unfiltered deliveries = %+v, want 204 success followed by 302 failure", got)
	}

	if got := list("?status=failure"); len(got) != 1 ||
		got[0].GUID != redirectGUID || got[0].StatusCode != http.StatusFound {
		t.Fatalf("failed deliveries = %+v, want only the final 302", got)
	}
}
