// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"context"
	"errors"
	"testing"
	"time"
)

// requireBlocked fails when done closes although an admitted create of the
// tracker has not returned.
func requireBlocked(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
		t.Fatalf("%s returned before the admitted create", what)
	case <-time.After(20 * time.Millisecond):
	}
}

func requireDone(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not happen", what)
	}
}

func TestCreatesCancelJoinsOnlyTheCreatesOfTheSandbox(t *testing.T) {
	t.Parallel()
	var creates Creates
	closedErr := errors.New("closed")
	first, releaseFirst, err := creates.Admit(context.Background(), "a", closedErr)
	if err != nil {
		t.Fatal(err)
	}
	other, releaseOther, err := creates.Admit(context.Background(), "b", closedErr)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseOther()

	done := make(chan struct{})
	go func() { defer close(done); creates.Cancel("a") }()
	requireDone(t, first.Done(), "the cancellation of the create")
	requireBlocked(t, done, "Cancel")
	releaseFirst()
	requireDone(t, done, "the return of Cancel")
	if other.Err() != nil {
		t.Fatalf("create of another sandbox: %v", other.Err())
	}
	if creates.Closed() {
		t.Fatal("Cancel closed the tracker")
	}
	_, release, err := creates.Admit(context.Background(), "a", closedErr)
	if err != nil {
		t.Fatalf("create after Cancel: %v", err)
	}
	release()
}

func TestCreatesCloseJoinsEveryCreateAndAdmitsNoMore(t *testing.T) {
	t.Parallel()
	var creates Creates
	closedErr := errors.New("closed")
	first, releaseFirst, err := creates.Admit(context.Background(), "a", closedErr)
	if err != nil {
		t.Fatal(err)
	}
	second, releaseSecond, err := creates.Admit(context.Background(), "b", closedErr)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() { defer close(done); creates.Close() }()
	requireDone(t, first.Done(), "the cancellation of the first create")
	requireDone(t, second.Done(), "the cancellation of the second create")
	if !creates.Closed() {
		t.Fatal("Close did not fence new creates")
	}
	if _, _, err := creates.Admit(context.Background(), "c", closedErr); !errors.Is(err, closedErr) {
		t.Fatalf("create after Close: %v, want %v", err, closedErr)
	}
	releaseFirst()
	requireBlocked(t, done, "Close")
	releaseSecond()
	requireDone(t, done, "the return of Close")
}
