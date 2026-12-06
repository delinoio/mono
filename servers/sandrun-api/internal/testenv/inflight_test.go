// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestRequestTrackerCountsRunningRequests(t *testing.T) {
	t.Parallel()
	tracker := &testenv.RequestTracker{}
	entered, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(tracker.Wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		entered <- struct{}{}
		<-release
	})))
	t.Cleanup(srv.Close)

	done := make(chan error, 1)
	go func() {
		resp, err := srv.Client().Get(srv.URL + "/svc/CreateRunnerProfile")
		if err == nil {
			err = resp.Body.Close()
		}
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("handler did not start")
	}
	if got := tracker.InFlight("/CreateRunnerProfile"); got != 1 {
		t.Fatalf("running requests during the handler = %d, want 1", got)
	}
	if got := tracker.InFlight("/UpdateRunnerProfile"); got != 0 {
		t.Fatalf("running requests of another path = %d, want 0", got)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := tracker.InFlight("/CreateRunnerProfile"); got != 0 {
		t.Fatalf("running requests after the handler returned = %d, want 0", got)
	}
}
