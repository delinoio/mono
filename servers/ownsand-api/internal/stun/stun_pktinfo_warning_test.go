// SPDX-License-Identifier: FSL-1.1-ALv2

package stun

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// startWithoutPktinfo serves a wildcard IPv4 listener whose packet-information
// setup fails, and returns the loopback address that reaches it, the function
// that cancels Serve and the channel that receives the result of Serve.
func startWithoutPktinfo(t *testing.T, s *Server) (target *net.UDPAddr, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	s.enablePktinfo = func(*net.UDPConn, net.IP) (bool, bool) { return false, false }
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- s.Serve(ctx, pc) }()
	t.Cleanup(func() {
		cancel()
		_ = pc.Close()
	})
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: pc.LocalAddr().(*net.UDPAddr).Port}, cancel, result
}

func listenLoopback(t *testing.T) *net.UDPConn {
	t.Helper()
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func awaitServe(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v, want nil after cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after cancellation")
	}
}

// Without packet information, a warning sink that is stalled must neither stop
// the fallback path from answering nor keep Serve from returning within the
// join bound.
func TestServeAnswersWhilePktinfoWarningSinkBlocks(t *testing.T) {
	t.Parallel()
	h := newBlockingHandler()
	release := sync.OnceFunc(func() { close(h.release) })
	// Runs after the Serve cleanup, so a failed test leaves no blocked goroutine.
	t.Cleanup(release)
	s := New(slog.New(h), 2048, 8192)
	s.statsJoinTimeout = 100 * time.Millisecond
	target, cancel, done := startWithoutPktinfo(t, s)

	select {
	case <-h.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the warning did not reach the log sink")
	}
	client := listenLoopback(t)
	if _, mapped := exchange(t, client, target); mapped.Port != client.LocalAddr().(*net.UDPAddr).Port {
		t.Errorf("XOR-MAPPED-ADDRESS port = %d, want %s", mapped.Port, client.LocalAddr())
	}
	cancel()
	awaitServe(t, done)
	if got := h.handledMessages(); len(got) != 0 {
		t.Fatalf("sink handled %v while it was blocked", got)
	}

	// The record that was in flight is still delivered once the sink resumes.
	release()
	want := []string{"stun_pktinfo_unavailable"}
	for deadline := time.Now().Add(5 * time.Second); !slices.Equal(h.handledMessages(), want); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("sink handled %v after release, want %v", h.handledMessages(), want)
		}
	}
}

// With a working sink, the warning is logged once, and Serve has written it by
// the time it returns, also when it is canceled right away.
func TestServeLogsPktinfoWarningBeforeItReturns(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	s := New(slog.New(slog.NewJSONHandler(&out, nil)), 2048, 8192)
	target, cancel, done := startWithoutPktinfo(t, s)

	cancel()
	awaitServe(t, done)
	var record struct{ Level, Msg, Addr string }
	// Unmarshal fails on more than one record.
	if err := json.Unmarshal(out.Bytes(), &record); err != nil {
		t.Fatalf("want one log record, got %q: %v", out.String(), err)
	}
	_, port, err := net.SplitHostPort(record.Addr)
	if err != nil {
		t.Fatalf("warning addr %q: %v", record.Addr, err)
	}
	if record.Level != "WARN" || record.Msg != "stun_pktinfo_unavailable" || port != strconv.Itoa(target.Port) {
		t.Errorf("warning = %+v, want WARN stun_pktinfo_unavailable for port %d", record, target.Port)
	}
}
