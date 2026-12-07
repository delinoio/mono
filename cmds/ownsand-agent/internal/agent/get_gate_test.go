// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
)

// gatedBucket closes done when the gate hook returns for the GET at firstPath.
func gatedBucket(t *testing.T, gate *getGate, firstPath string) (url string, done <-chan struct{}) {
	t.Helper()
	finished := make(chan struct{})
	var once sync.Once
	b := bucketWithHook(t, func(r *http.Request) int {
		status := gate.hook(r)
		if r.Method == http.MethodGet && r.URL.Path == firstPath {
			once.Do(func() { close(finished) })
		}
		return status
	})
	t.Cleanup(gate.Release)
	return b.URL, finished
}

func getWithContext(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	// A GET that reaches the empty bucket receives a 404.
	if resp.StatusCode != http.StatusNotFound {
		resp.Body.Close()
		return fmt.Errorf("GET status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
	return resp.Body.Close()
}

// TestGetGateEndsWhenTheRequestIsCanceled checks that a blocked download ends
// when its client goes away, without any release of the gate.
func TestGetGateEndsWhenTheRequestIsCanceled(t *testing.T) {
	id, _ := uuidv7.NewString()
	gate := newGetGate(id)
	firstPath := "/" + id + "/1"
	url, done := gatedBucket(t, gate, firstPath)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- getWithContext(ctx, url+firstPath) }()
	waitClosed(t, gate.holding, "the gated download to wait at the gate")
	select {
	case <-done:
		t.Fatal("the hook ended before the request was canceled or the gate released")
	default:
	}
	cancel()
	waitClosed(t, done, "the hook to end after the cancellation")
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("gated GET error = %v, want %v", err, context.Canceled)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the gated GET result after cancellation")
	}
	select {
	case <-gate.release:
		t.Fatal("the cancellation released the gate")
	default:
	}
}

// TestGetGateWaitsForReleaseAndPassesOtherRequests checks that the first
// matching download waits for the release, that releasing twice is safe, and
// that other requests and later downloads do not wait.
func TestGetGateWaitsForReleaseAndPassesOtherRequests(t *testing.T) {
	id, _ := uuidv7.NewString()
	other, _ := uuidv7.NewString()
	gate := newGetGate(id)
	firstPath := "/" + id + "/1"
	url, firstHookDone := gatedBucket(t, gate, firstPath)
	firstResult := make(chan error, 1)
	go func() { firstResult <- getWithContext(t.Context(), url+firstPath) }()
	waitClosed(t, gate.holding, "the gated download to wait at the gate")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := getWithContext(ctx, url+"/"+other+"/1"); err != nil {
		t.Fatalf("request for another snapshot: %v", err)
	}
	if err := getWithContext(ctx, url+"/"+id+"/2"); err != nil {
		t.Fatalf("later matching download before release: %v", err)
	}
	select {
	case <-firstHookDone:
		t.Fatal("the first download did not wait for the release")
	default:
	}
	gate.Release()
	gate.Release()
	waitClosed(t, firstHookDone, "the first download after release")
	select {
	case err := <-firstResult:
		if err != nil {
			t.Fatalf("gated download: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the first GET response after release")
	}
	if got := gate.count(); got != 2 {
		t.Fatalf("gets = %d, want 2", got)
	}
}

// gatedFixtureConstructor creates the gated import fixture of a subtest.
type gatedFixtureConstructor func(t *testing.T, id string, tweak func(*Options)) (*getGate, *importFixture)

// runGatedSubtestWithBlockedDownload runs a subtest that exits while a
// download waits at the gate, and returns the gate. The subtest's own t owns
// the fixture, so its cleanups, and the teardown observations, finish before
// this function returns.
func runGatedSubtestWithBlockedDownload(t *testing.T, releaseEarly bool) *getGate {
	t.Helper()
	newFixture := gatedFixtureConstructor(newGatedImportFixture)
	if !releaseEarly {
		newFixture = func(t *testing.T, id string, tweak func(*Options)) (*getGate, *importFixture) {
			return newGatedImportFixtureWith(t, id, tweak, false)
		}
	}
	return runGatedSubtestWith(t, newFixture)
}

// runGatedSubtestWith is runGatedSubtestWithBlockedDownload with the fixture
// constructor of the subtest. A subtest that fails before it assigns the gate,
// for example in the setup of its fixture, ends the parent test too: the
// diagnostic of the child stays, and the caller never sees a nil gate.
func runGatedSubtestWith(t *testing.T, newFixture gatedFixtureConstructor) *getGate {
	t.Helper()
	id, _ := uuidv7.NewString()
	var gate *getGate
	// The parent releases the gate of a fixture without the early release, so
	// that a download that still waits cannot outlive the test.
	t.Cleanup(func() {
		if gate != nil {
			gate.Release()
		}
	})
	ok := t.Run("body exits with a blocked download", func(t *testing.T) {
		g, f := newFixture(t, id, nil)
		gate = g
		f.h.sendCommand(f.stage(t, id, false))
		waitClosed(t, gate.holding, "the first download to wait at the gate")
		// The subtest ends here without releasing the gate.
	})
	if !ok || gate == nil {
		// The child already failed the parent; stop before any assertion
		// reads the gate.
		t.FailNow()
	}
	return gate
}

// TestGatedImportFixtureReleasesTheGateOnCleanup checks that a test that
// ends while a download waits at the gate does not strand the teardown: the
// cleanup registered by the fixture releases it before the bucket and the
// agent wait for it. The check observes the gate at the entry of both
// teardown steps, so a later release cannot hide a wrong order.
func TestGatedImportFixtureReleasesTheGateOnCleanup(t *testing.T) {
	gate := runGatedSubtestWithBlockedDownload(t, true)
	select {
	case <-gate.release:
	default:
		t.Fatal("the fixture cleanup did not release the gate")
	}
	seen, held := gate.teardownObservations()
	if want := []teardownStage{teardownAgent, teardownBucket}; !slices.Equal(seen, want) {
		t.Fatalf("teardown steps seen = %v, want %v", seen, want)
	}
	if len(held) != 0 {
		t.Fatalf("teardown steps that started while the gate was held = %v, want none", held)
	}
}

// TestGatedImportFixtureWithoutEarlyReleaseStartsTeardownHeld is the negative
// control of the ordering check: a fixture variant without the early release
// starts both teardown steps while the gate is held.
func TestGatedImportFixtureWithoutEarlyReleaseStartsTeardownHeld(t *testing.T) {
	gate := runGatedSubtestWithBlockedDownload(t, false)
	_, held := gate.teardownObservations()
	if want := []teardownStage{teardownAgent, teardownBucket}; !slices.Equal(held, want) {
		t.Fatalf("teardown steps that started while the gate was held = %v, want %v", held, want)
	}
}

// gatedSubtestSetupFailureEnv makes the helper test below run the shared
// helper with a fixture constructor that fails during setup. The test only
// runs in the child process of TestGatedSubtestSetupFailureEndsTheParent.
const gatedSubtestSetupFailureEnv = "OWNSAND_TEST_GATED_SUBTEST_SETUP_FAILURE"

const gatedSubtestSetupFailureMessage = "injected fixture setup failure"

func TestGatedSubtestSetupFailureHelper(t *testing.T) {
	if os.Getenv(gatedSubtestSetupFailureEnv) == "" {
		t.Skip("runs only as the child process of TestGatedSubtestSetupFailureEndsTheParent")
	}
	gate := runGatedSubtestWith(t, func(t *testing.T, id string, tweak func(*Options)) (*getGate, *importFixture) {
		t.Fatal(gatedSubtestSetupFailureMessage)
		return nil, nil
	})
	// Reaching this line means that the helper returned after a failed child;
	// a gate assertion on the nil gate would panic.
	fmt.Println("helper returned after the failed child", gate == nil)
}

// TestGatedSubtestSetupFailureEndsTheParent checks that a child whose fixture
// setup fails leaves its own diagnostic and a failed parent, without a nil
// pointer panic or an assertion on the missing gate. A failed child cannot be
// observed in this process without failing this test, so it runs the failing
// test in a child process of this test binary.
func TestGatedSubtestSetupFailureEndsTheParent(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestGatedSubtestSetupFailureHelper$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(), gatedSubtestSetupFailureEnv+"=1")
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("child run error = %v, want a failing exit status\n%s", err, out)
	}
	text := string(out)
	for _, want := range []string{gatedSubtestSetupFailureMessage, "--- FAIL: TestGatedSubtestSetupFailureHelper/body_exits_with_a_blocked_download", "--- FAIL: TestGatedSubtestSetupFailureHelper "} {
		if !strings.Contains(text, want) {
			t.Fatalf("child output does not contain %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"panic", "nil pointer", "the first download to wait", "helper returned after the failed child"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("child output contains %q:\n%s", unwanted, text)
		}
	}
}
