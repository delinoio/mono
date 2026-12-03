// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package cli

import (
	"context"
	"errors"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestMemberAcceptFIFOEndsOnCancel(t *testing.T) {
	for _, tc := range []struct {
		name       string
		withWriter bool
		data       string
	}{
		{name: "no writer"},
		{name: "idle writer", withWriter: true},
		{name: "partial line", withWriter: true, data: "osi_from_stdin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			fifo := makeFIFO(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan result, 1)
			go func() {
				done <- r.runCtx(ctx, "--no-color", "member", "accept", "--secret-file", fifo)
			}()

			if tc.withWriter {
				writer := openTestFIFOWriter(t, fifo)
				defer writer.Close()
				if tc.data != "" {
					if _, err := writer.WriteString(tc.data); err != nil {
						t.Fatal(err)
					}
				}
			}
			select {
			case res := <-done:
				t.Fatalf("member accept ended before cancellation: %+v", res)
			case <-time.After(300 * time.Millisecond):
			}

			cancel()
			var res result
			select {
			case res = <-done:
			case <-time.After(5 * time.Second):
				if !tc.withWriter {
					// Release the blocked open if the regression returns.
					_ = openTestFIFOWriter(t, fifo).Close()
				}
				t.Fatal("member accept did not end after cancellation")
			}
			if !tc.withWriter {
				// Release the abandoned open and let it return a descriptor.
				lateWriter := openTestFIFOWriter(t, fifo)
				defer lateWriter.Close()
			}
			if want := (result{code: ExitInterrupted, stderr: "error: interrupted\n"}); res != want {
				t.Fatalf("member accept after cancellation = %+v, want %+v", res, want)
			}
			if calls := r.f.callNames(); len(calls) != 0 {
				t.Errorf("API received calls after cancellation: %v", calls)
			}

			deadline := time.Now().Add(5 * time.Second)
			for {
				probe, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
				if errors.Is(err, syscall.ENXIO) {
					break
				}
				if err != nil {
					t.Fatalf("probe FIFO for readers: %v", err)
				}
				_ = probe.Close()
				if time.Now().After(deadline) {
					t.Fatal("the canceled command kept the FIFO read end open")
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestMemberAcceptFIFOReadsFirstLine(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
	}{
		// A reader that waited for a second line or for EOF would block on
		// this fixture, because the writer stays open until the command
		// returns.
		{name: "single line", data: " osi_from_stdin \n"},
		{name: "ignored second line", data: " osi_from_stdin \nignored second line\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			fifo := makeFIFO(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan result, 1)
			go func() {
				done <- r.runCtx(ctx, "--no-color", "member", "accept", "--secret-file", fifo)
			}()
			// Keep the writer open, with no EOF, until the test ends: the
			// deferred Close runs after the command has returned.
			writer := openTestFIFOWriter(t, fifo)
			defer writer.Close()
			if _, err := writer.WriteString(tc.data); err != nil {
				t.Fatal(err)
			}
			select {
			case res := <-done:
				if res.code != ExitOK {
					t.Fatalf("member accept from FIFO: %+v", res)
				}
			case <-ctx.Done():
				t.Fatal("member accept did not return after receiving the first line")
			}
			// The fake relay rejects any secret other than the trimmed
			// first line, so one accepted call proves the parsed value.
			if calls := r.f.callNames(); !slices.Equal(calls, []string{"AcceptInvitation"}) {
				t.Errorf("want one AcceptInvitation request, got %v", calls)
			}
		})
	}
}
