// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
)

type displayNameDirectory func(context.Context, string) (directory.User, error)

func (lookup displayNameDirectory) User(ctx context.Context, id string) (directory.User, error) {
	return lookup(ctx, id)
}

func TestDisplayNamesBoundedAndIndependent(t *testing.T) {
	t.Parallel()
	ids := make([]string, 20)
	for i := range ids {
		ids[i] = fmt.Sprintf("u%d", i)
	}
	entered := make(chan string, len(ids))
	release := make(chan struct{})
	var inFlight atomic.Int64
	var exceededLimit atomic.Bool
	lookup := displayNameDirectory(func(ctx context.Context, id string) (directory.User, error) {
		if inFlight.Add(1) > 8 {
			exceededLimit.Store(true)
		}
		defer inFlight.Add(-1)
		entered <- id
		select {
		case <-release:
		case <-ctx.Done():
			return directory.User{}, ctx.Err()
		}
		switch id {
		case "u1":
			return directory.User{}, errors.New("directory unavailable")
		case "u2":
			return directory.User{}, directory.ErrUserNotFound
		default:
			return directory.User{Name: "name-" + id}, nil
		}
	})
	var logs bytes.Buffer
	h := &BillingAccountHandler{Service: &Service{
		directory: lookup,
		logger:    slog.New(slog.NewJSONHandler(&logs, nil)),
	}}
	done := make(chan []string, 1)
	go func() { done <- h.displayNames(t.Context(), ids) }()

	first := make(map[string]bool)
	for range 8 {
		select {
		case id := <-entered:
			first[id] = true
		case <-time.After(2 * time.Second):
			t.Fatal("eight lookups did not start")
		}
	}
	if len(first) != 8 {
		t.Fatalf("first lookups = %v, want eight distinct IDs", first)
	}
	select {
	case id := <-entered:
		t.Fatalf("lookup %s started while all eight slots were occupied", id)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)

	var names []string
	select {
	case names = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("lookups did not finish after release")
	}
	if exceededLimit.Load() {
		t.Error("more than eight lookups were active at once")
	}
	if len(names) != len(ids) {
		t.Fatalf("got %d names, want %d", len(names), len(ids))
	}
	for i, id := range ids {
		want := "name-" + id
		if id == "u1" || id == "u2" {
			want = ""
		}
		if names[i] != want {
			t.Errorf("name for %s = %q, want %q", id, names[i], want)
		}
	}
	var event struct {
		Level    string `json:"level"`
		Message  string `json:"msg"`
		Failures int64  `json:"failures"`
	}
	if err := json.Unmarshal(logs.Bytes(), &event); err != nil {
		t.Fatalf("expected exactly one warning record, got %q: %v", &logs, err)
	}
	if event.Level != slog.LevelWarn.String() || event.Message != "logto_display_names_unavailable" || event.Failures != 1 {
		t.Errorf("unexpected warning record: %s", &logs)
	}
}

func TestDisplayNamesSharesDeadline(t *testing.T) {
	t.Parallel()
	deadlines := make(chan time.Time, 9)
	lookup := displayNameDirectory(func(ctx context.Context, id string) (directory.User, error) {
		deadline, _ := ctx.Deadline()
		deadlines <- deadline
		return directory.User{Name: id}, nil
	})
	h := &BillingAccountHandler{Service: &Service{directory: lookup}}
	ids := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}
	start := time.Now()
	names := h.displayNames(t.Context(), ids)
	end := time.Now()
	close(deadlines)
	var shared time.Time
	for deadline := range deadlines {
		if deadline.Before(start.Add(5*time.Second)) || deadline.After(end.Add(5*time.Second)) {
			t.Fatalf("deadline = %v, want five seconds from the start of the fan-out", deadline)
		}
		if shared.IsZero() {
			shared = deadline
		}
		if !deadline.Equal(shared) {
			t.Fatalf("deadline = %v, want shared deadline %v", deadline, shared)
		}
	}
	for i, id := range ids {
		if names[i] != id {
			t.Errorf("name at index %d = %q, want %q", i, names[i], id)
		}
	}
}
