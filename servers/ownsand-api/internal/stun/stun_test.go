// SPDX-License-Identifier: FSL-1.1-ALv2

package stun

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	pionstun "github.com/pion/stun/v3"

	"github.com/delinoio/mono/servers/ownsand-api/internal/config"
)

func TestLogStatsEmitsNonemptySamples(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		s := New(slog.New(slog.NewJSONHandler(&logs, nil)), 2048, 8192)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go s.logStats(ctx)
		synctest.Wait()

		type sample struct {
			Message     string `json:"msg"`
			Requests    int64  `json:"requests"`
			Responses   int64  `json:"responses"`
			RateLimited int64  `json:"rate_limited"`
			Invalid     int64  `json:"invalid"`
			SendFailed  int64  `json:"send_failed"`
		}
		checkSample := func(want sample) {
			t.Helper()
			time.Sleep(statsInterval)
			synctest.Wait()
			if want == (sample{}) {
				if logs.Len() != 0 {
					t.Errorf("empty sample logged %s", logs.String())
				}
				logs.Reset()
				return
			}
			want.Message = "stun_stats"
			var got sample
			if err := json.Unmarshal(logs.Bytes(), &got); err != nil {
				t.Errorf("expected one record for %+v, got %q: %v", want, logs.String(), err)
			} else if got != want {
				t.Errorf("record = %+v, want %+v", got, want)
			}
			logs.Reset()
		}

		s.requests.Add(1)
		checkSample(sample{Requests: 1})
		s.responses.Add(1)
		checkSample(sample{Responses: 1})
		s.limited.Add(1)
		checkSample(sample{RateLimited: 1})
		s.invalid.Add(1)
		checkSample(sample{Invalid: 1})
		s.sendFailed.Add(1)
		checkSample(sample{SendFailed: 1})
		s.requests.Add(9)
		s.responses.Add(4)
		s.limited.Add(3)
		s.invalid.Add(2)
		s.sendFailed.Add(5)
		checkSample(sample{Requests: 9, Responses: 4, RateLimited: 3, Invalid: 2, SendFailed: 5})
		checkSample(sample{})
	})
}

// A 20-byte STUN header and four bytes per empty attribute fill maxDatagram.
const maxUnknownRequiredAttributes = (maxDatagram - headerSize) / 4

func bindingRequestWithUnknownRequired(count int) *pionstun.Message {
	setters := []pionstun.Setter{pionstun.TransactionID, pionstun.BindingRequest}
	for i := range count {
		setters = append(setters, pionstun.RawAttribute{Type: 0x0100 + pionstun.AttrType(i)})
	}
	return pionstun.MustBuild(setters...)
}

// The smallest accepted burst must admit every response the server builds:
// the limiter drops a response larger than the whole burst.
func TestResponsesFitMinimumBurst(t *testing.T) {
	plain := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest, pionstun.Fingerprint)
	unknown := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest,
		pionstun.RawAttribute{Type: 0x0030, Value: []byte{1, 2, 3, 4}}, pionstun.Fingerprint)
	ipv4 := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 4000}
	ipv6 := &net.UDPAddr{IP: net.ParseIP("2001:db8::1"), Port: 4000}
	largest := bindingRequestWithUnknownRequired(maxUnknownRequiredAttributes)
	if len(largest.Raw) != maxDatagram {
		t.Fatalf("largest request is %d bytes, want %d", len(largest.Raw), maxDatagram)
	}
	for name, tc := range map[string]struct {
		req      *pionstun.Message
		src      *net.UDPAddr
		wantSize int
	}{
		"ipv4 success":     {plain, ipv4, 40},
		"ipv6 success":     {plain, ipv6, 52},
		"ipv4 420":         {unknown, ipv4, 64},
		"ipv6 420":         {unknown, ipv6, 64},
		"420 with 2 types": {bindingRequestWithUnknownRequired(2), ipv4, 64},
		"420 with 3 types": {bindingRequestWithUnknownRequired(3), ipv4, 68},
		"largest 420":      {largest, ipv4, 800},
	} {
		resp, err := Respond(tc.req.Raw, tc.src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(resp) != tc.wantSize {
			t.Errorf("%s: response is %d bytes, want %d", name, len(resp), tc.wantSize)
		}
		if len(resp) > config.MinSTUNRateBurstBytes {
			t.Errorf("%s: response of %d bytes exceeds the %d-byte minimum burst", name, len(resp), config.MinSTUNRateBurstBytes)
		}
	}
}

func TestResponsesFitMinimumBurstOverUDP(t *testing.T) {
	for _, tc := range []struct {
		name     string
		count    int
		wantSize int
	}{
		{"3 unknown types", 3, 68},
		{"maximum unknown types", maxUnknownRequiredAttributes, 800},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			s := New(slog.New(slog.NewJSONHandler(io.Discard, nil)), config.DefaultSTUNRateBytesPerSecond, config.MinSTUNRateBurstBytes)
			startTestServer(t, s, pc)

			client, err := net.DialUDP("udp4", nil, pc.LocalAddr().(*net.UDPAddr))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			req := bindingRequestWithUnknownRequired(tc.count)
			if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := client.Write(req.Raw); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, maxDatagram)
			n, err := client.Read(buf)
			if err != nil {
				t.Fatal(err)
			}
			if n != tc.wantSize {
				t.Fatalf("response is %d bytes, want %d", n, tc.wantSize)
			}
			resp := &pionstun.Message{Raw: buf[:n]}
			if err := resp.Decode(); err != nil {
				t.Fatal(err)
			}
			var code pionstun.ErrorCodeAttribute
			if resp.Type != pionstun.BindingError || resp.TransactionID != req.TransactionID ||
				code.GetFrom(resp) != nil || code.Code != pionstun.CodeUnknownAttribute {
				t.Fatalf("response type %v, transaction %x, code %v", resp.Type, resp.TransactionID, code)
			}
			if reqs, resps, limited := waitForOutcomes(s.Stats, 1, 5*time.Second); reqs != 1 || resps != 1 || limited != 0 {
				t.Fatalf("requests %d, responses %d, limited %d", reqs, resps, limited)
			}
		})
	}
}

func startTestServer(t *testing.T, s *Server, pc net.PacketConn) {
	t.Helper()
	const shutdownTimeout = 5 * time.Second
	ctx := t.Context()
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, pc) }()
	t.Cleanup(func() {
		// The test context is canceled before cleanup starts.
		if err := waitForServeShutdown(pc, done, shutdownTimeout); err != nil {
			t.Error(err)
		}
	})
}

func waitForServeShutdown(pc net.PacketConn, done <-chan error, timeout time.Duration) error {
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("STUN server shutdown: %w", err)
		}
		return nil
	case <-time.After(timeout):
		_ = pc.Close()
		return fmt.Errorf("STUN server did not stop within %s of cancellation", timeout)
	}
}

func TestBindingResponseCarriesSourceAddress(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := New(slog.New(slog.NewJSONHandler(io.Discard, nil)), 2048, 8192)
	startTestServer(t, s, pc)

	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	req := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest, pionstun.Fingerprint)
	if _, err := client.WriteTo(req.Raw, pc.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1500)
	n, _, err := client.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	resp := &pionstun.Message{Raw: buf[:n]}
	if err := resp.Decode(); err != nil {
		t.Fatal(err)
	}
	if !resp.Contains(pionstun.AttrFingerprint) {
		t.Fatalf("response %v lacks the FINGERPRINT attribute", resp)
	}
	if err := pionstun.Fingerprint.Check(resp); err != nil {
		t.Fatalf("response FINGERPRINT is invalid: %v", err)
	}
	var xor pionstun.XORMappedAddress
	if err := xor.GetFrom(resp); err != nil {
		t.Fatal(err)
	}
	local := client.LocalAddr().(*net.UDPAddr)
	if resp.Type != pionstun.BindingSuccess || resp.TransactionID != req.TransactionID || !xor.IP.Equal(local.IP) || xor.Port != local.Port {
		t.Fatalf("response %v maps %v, want %v", resp.Type, xor, local)
	}
}

// fakePacketConn is an in-memory net.PacketConn. ReadFrom returns the
// datagrams queued with enqueue, each with the source address the test
// chose, and WriteTo records the destination of every response. It lets a
// test use several source IPs without binding loopback aliases, which are
// not available on every CI platform (macOS binds only 127.0.0.1).
type fakePacketConn struct {
	in     chan fakeDatagram
	closed chan struct{}
	once   sync.Once

	mu     sync.Mutex
	writes []net.Addr
	// failWrites is the number of upcoming WriteTo calls that fail.
	failWrites int
}

type fakeDatagram struct {
	payload []byte
	src     net.Addr
}

func newFakePacketConn() *fakePacketConn {
	return &fakePacketConn{in: make(chan fakeDatagram, 64), closed: make(chan struct{})}
}

func (c *fakePacketConn) enqueue(payload []byte, src *net.UDPAddr) {
	c.in <- fakeDatagram{payload: payload, src: src}
}

func (c *fakePacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case d := <-c.in:
		return copy(p, d.payload), d.src, nil
	case <-c.closed:
		return 0, nil, net.ErrClosed
	}
}

func (c *fakePacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failWrites > 0 {
		c.failWrites--
		return 0, errors.New("write failed")
	}
	c.writes = append(c.writes, addr)
	return len(p), nil
}

func (c *fakePacketConn) writtenTo() []net.Addr {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]net.Addr(nil), c.writes...)
}

func (c *fakePacketConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *fakePacketConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4(192, 0, 2, 100), Port: 3478}
}
func (c *fakePacketConn) SetDeadline(time.Time) error      { return nil }
func (c *fakePacketConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fakePacketConn) SetWriteDeadline(time.Time) error { return nil }

// A Serve stand-in that blocks in ReadFrom until the connection is closed
// explicitly must produce a reported shutdown failure inside a synctest
// bubble, not a deadlock panic, and the timeout path must release the read.
func TestWaitForServeShutdownReleasesStuckConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pc := newFakePacketConn()
		// Release the stand-in even if the helper fails to close the connection,
		// so a failed assertion is not masked by a bubble deadlock panic.
		defer func() { _ = pc.Close() }()
		done := make(chan error, 1)
		go func() {
			_, _, err := pc.ReadFrom(make([]byte, 1))
			if errors.Is(err, net.ErrClosed) {
				err = nil
			}
			done <- err
		}()
		synctest.Wait()

		err := waitForServeShutdown(pc, done, 5*time.Second)
		if err == nil || !strings.Contains(err.Error(), "did not stop") {
			t.Fatalf("shutdown error = %v, want a did-not-stop failure", err)
		}
		select {
		case <-pc.closed:
		default:
			t.Fatal("connection was not closed on shutdown timeout")
		}
		if err := <-done; err != nil {
			t.Fatalf("released read error = %v", err)
		}
	})
}

func TestServeRejectsInvalidDatagramLengths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pc := newFakePacketConn()
		s := New(slog.New(slog.NewJSONHandler(io.Discard, nil)), 1024, 4096)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Serve(ctx, pc) }()
		defer func() {
			cancel()
			// Bound the wait in fake time: if Serve stops closing pc on
			// cancellation, report a failure instead of a bubble deadlock.
			if err := waitForServeShutdown(pc, done, 5*time.Second); err != nil {
				t.Error(err)
			}
		}()

		plain := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest, pionstun.Fingerprint)
		maximum := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest,
			pionstun.RawAttribute{Type: 0x8030, Value: make([]byte, maxDatagram-headerSize-4)})
		oversized := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest,
			pionstun.RawAttribute{Type: 0x8030, Value: make([]byte, maxDatagram-headerSize)})
		src := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 4000}

		for i, raw := range [][]byte{
			plain.Raw[:len(plain.Raw)-1],
			append(bytes.Clone(plain.Raw), 0),
			append(bytes.Clone(maximum.Raw), 0),
			oversized.Raw,
		} {
			pc.enqueue(raw, src)
			synctest.Wait()
			want := int64(i + 1)
			requests, responses, limited := s.Stats()
			if invalid := s.invalid.Load(); requests != want || responses != 0 || limited != 0 || invalid != want {
				t.Fatalf("%d-byte packet: requests %d, responses %d, limited %d, invalid %d; want %d, 0, 0, %d",
					len(raw), requests, responses, limited, invalid, want, want)
			}
		}
		if writes := pc.writtenTo(); len(writes) != 0 {
			t.Fatalf("invalid datagrams produced %d writes", len(writes))
		}

		pc.enqueue(maximum.Raw, src)
		pc.enqueue(plain.Raw, src)
		synctest.Wait()
		requests, responses, limited := s.Stats()
		if invalid, writes := s.invalid.Load(), len(pc.writtenTo()); requests != 6 || responses != 2 || limited != 0 || invalid != 4 || writes != 2 {
			t.Fatalf("requests %d, responses %d, limited %d, invalid %d, writes %d; want 6, 2, 0, 4, 2",
				requests, responses, limited, invalid, writes)
		}
	})
}

// The byte budget is per source IP: one source that exhausts its budget is
// dropped, and a different source still gets a response. A single global
// bucket would drop the second source and fail this test.
func TestRateLimitPerSource(t *testing.T) {
	pc := newFakePacketConn()
	// A budget of about two responses and almost no refill.
	s := New(slog.New(slog.NewJSONHandler(io.Discard, nil)), 1, 100)
	startTestServer(t, s, pc)

	first := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 4000}
	second := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 2), Port: 4000}
	for i := 0; i < 10; i++ {
		req := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest)
		pc.enqueue(req.Raw, first)
	}
	req, resp, limited := waitForOutcomes(s.Stats, 10, 5*time.Second)
	if req != 10 || resp == 0 || resp > 3 || limited != req-resp {
		t.Fatalf("first source: requests %d, responses %d, limited %d", req, resp, limited)
	}

	// The first source has no budget left; a different source is unaffected.
	other := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest)
	pc.enqueue(other.Raw, second)
	req, resp2, limited2 := waitForOutcomes(s.Stats, 11, 5*time.Second)
	if req != 11 || resp2 != resp+1 || limited2 != limited {
		t.Fatalf("second source: requests %d, responses %d (was %d), limited %d (was %d); want one more response and no more drops",
			req, resp2, resp, limited2, limited)
	}
	var toFirst, toSecond int
	for _, addr := range pc.writtenTo() {
		switch addr.String() {
		case first.String():
			toFirst++
		case second.String():
			toSecond++
		default:
			t.Fatalf("response sent to unexpected address %v", addr)
		}
	}
	if int64(toFirst) != resp || toSecond != 1 {
		t.Fatalf("responses addressed to %v: %d, to %v: %d; want %d and 1", first, toFirst, second, toSecond, resp)
	}
}

func TestServeCountsSendFailuresAndKeepsAnswering(t *testing.T) {
	pc := newFakePacketConn()
	pc.failWrites = 1
	s := New(slog.New(slog.NewJSONHandler(io.Discard, nil)), 2048, 8192)
	startTestServer(t, s, pc)

	first := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 4000}
	second := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 2), Port: 4000}
	pc.enqueue(pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest).Raw, first)
	pc.enqueue(pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest).Raw, second)

	deadline := time.Now().Add(5 * time.Second)
	for s.responses.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	req, resp, limited := s.Stats()
	if req != 2 || resp != 1 || limited != 0 || s.sendFailed.Load() != 1 || s.invalid.Load() != 0 {
		t.Fatalf("requests %d, responses %d, rate limited %d, send failed %d, invalid %d; want 2, 1, 0, 1, 0",
			req, resp, limited, s.sendFailed.Load(), s.invalid.Load())
	}
	if got := pc.writtenTo(); len(got) != 1 || got[0].String() != second.String() {
		t.Fatalf("responses written to %v, want only %v", got, second)
	}
}

// waitForOutcomes polls stats until a single sample has at least want requests
// and at least want outcomes (responses plus limited drops). At the deadline,
// it returns the last sample so callers can check the exact counts.
func waitForOutcomes(stats func() (int64, int64, int64), want int64, timeout time.Duration) (req, resp, limited int64) {
	deadline := time.Now().Add(timeout)
	for {
		req, resp, limited = stats()
		if (req >= want && resp+limited >= want) || !time.Now().Before(deadline) {
			return req, resp, limited
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWaitForOutcomes(t *testing.T) {
	// Run inside a synctest bubble so the polling sleeps and deadlines use the
	// virtual clock and the test does not depend on real time.
	synctest.Test(t, func(t *testing.T) {
		samples := [][3]int64{{10, 5, 4}, {10, 5, 4}, {10, 6, 4}}
		calls := 0
		stats := func() (int64, int64, int64) {
			i := calls
			if i >= len(samples) {
				i = len(samples) - 1
			}
			calls++
			return samples[i][0], samples[i][1], samples[i][2]
		}
		req, resp, limited := waitForOutcomes(stats, 10, 5*time.Second)
		if req != 10 || resp != 6 || limited != 4 || calls != 3 {
			t.Fatalf("got %d/%d/%d after %d calls", req, resp, limited, calls)
		}

		samples = [][3]int64{{9, 2, 8}, {10, 2, 8}}
		calls = 0
		req, resp, limited = waitForOutcomes(stats, 10, 5*time.Second)
		if req != 10 || resp != 2 || limited != 8 || calls != 2 {
			t.Errorf("stale request count: got %d/%d/%d after %d calls, want 10/2/8 after 2 calls", req, resp, limited, calls)
		}

		// Missing outcomes return the incomplete sample only at the deadline. The
		// bubble's fake clock makes the elapsed time exact, so an early return fails.
		const missingTimeout = 30 * time.Millisecond
		missingStart := time.Now()
		req, resp, limited = waitForOutcomes(func() (int64, int64, int64) { return 10, 5, 4 }, 10, missingTimeout)
		if resp+limited != 9 || req != 10 || resp != 5 || limited != 4 {
			t.Fatalf("timeout sample %d/%d/%d, want 10/5/4", req, resp, limited)
		}
		if elapsed := time.Since(missingStart); elapsed != missingTimeout {
			t.Fatalf("missing outcomes returned after %s, want exactly %s", elapsed, missingTimeout)
		}

		timeout := 30 * time.Millisecond
		start := time.Now()
		req, resp, limited = waitForOutcomes(func() (int64, int64, int64) { return 9, 2, 8 }, 10, timeout)
		if elapsed := time.Since(start); req != 9 || resp != 2 || limited != 8 || elapsed < timeout {
			t.Errorf("stale request timeout: got %d/%d/%d after %s, want 9/2/8 after at least %s", req, resp, limited, elapsed, timeout)
		}
	})
}

func TestRejectsNonBinding(t *testing.T) {
	if _, err := Respond([]byte("hello"), &net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5}); err == nil {
		t.Fatal("garbage answered")
	}
	ind := pionstun.MustBuild(pionstun.TransactionID, pionstun.NewType(pionstun.MethodBinding, pionstun.ClassIndication))
	if _, err := Respond(ind.Raw, &net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5}); err == nil {
		t.Fatal("indication answered")
	}
}

func TestRespondRequiresExactDatagramLength(t *testing.T) {
	src := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 4000}
	req := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest, pionstun.Fingerprint)
	for _, tc := range []struct {
		name    string
		raw     []byte
		wantErr bool
	}{
		{"exact", req.Raw, false},
		{"short", req.Raw[:len(req.Raw)-1], true},
		{"trailing byte", append(bytes.Clone(req.Raw), 0), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := Respond(tc.raw, src)
			if (err != nil) != tc.wantErr || (resp == nil) != tc.wantErr {
				t.Fatalf("Respond returned %x, %v, want error: %t", resp, err, tc.wantErr)
			}
		})
	}
}

func TestRejectsReservedHeaderBits(t *testing.T) {
	src := &net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5}
	// Changing the header would also invalidate a request fingerprint.
	req := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest)
	if resp, err := Respond(req.Raw, src); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	} else {
		m := &pionstun.Message{Raw: resp}
		var xor pionstun.XORMappedAddress
		if err := m.Decode(); err != nil || m.Type != pionstun.BindingSuccess || m.TransactionID != req.TransactionID ||
			xor.GetFrom(m) != nil || !xor.IP.Equal(src.IP) || xor.Port != src.Port || !m.Contains(pionstun.AttrFingerprint) {
			t.Fatalf("bad response %v %v", m, err)
		}
	}
	for _, bits := range []byte{0x40, 0x80, 0xC0} {
		raw := bytes.Clone(req.Raw)
		raw[0] |= bits
		if resp, err := Respond(raw, src); err == nil || resp != nil {
			t.Fatalf("bits %#x answered: %v %v", bits, resp, err)
		}
	}
}

func TestServeCountsReservedHeaderBitsInvalid(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := New(slog.New(slog.NewJSONHandler(io.Discard, nil)), 2048, 8192)
	startTestServer(t, s, pc)

	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	req := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest)
	if _, err := client.WriteTo(req.Raw, pc.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	n, _, err := client.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	resp := &pionstun.Message{Raw: buf[:n]}
	if err := resp.Decode(); err != nil || resp.Type != pionstun.BindingSuccess || resp.TransactionID != req.TransactionID {
		t.Fatalf("bad control response %v %v", resp, err)
	}
	wantInvalid := s.invalid.Load() + 1

	raw := bytes.Clone(req.Raw)
	raw[0] |= 0x80
	if _, err := client.WriteTo(raw, pc.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := client.SetReadDeadline(time.Now().Add(300 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if n, _, err := client.ReadFrom(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected read timeout, got %d response bytes, error %v", n, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for s.invalid.Load() != wantInvalid {
		if time.Now().After(deadline) {
			t.Fatalf("invalid = %d, want %d", s.invalid.Load(), wantInvalid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRespondAcceptsValidAndOmittedFingerprints(t *testing.T) {
	src := &net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5}
	for name, req := range map[string]*pionstun.Message{
		"valid fingerprint":   pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest, pionstun.Fingerprint),
		"omitted fingerprint": pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest),
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := Respond(req.Raw, src)
			if err != nil {
				t.Fatal(err)
			}
			resp := &pionstun.Message{Raw: raw}
			if err := resp.Decode(); err != nil {
				t.Fatal(err)
			}
			if !resp.Contains(pionstun.AttrFingerprint) {
				t.Fatalf("response %v lacks the FINGERPRINT attribute", resp)
			}
			if err := pionstun.Fingerprint.Check(resp); err != nil {
				t.Fatalf("response FINGERPRINT is invalid: %v", err)
			}
			var mapped pionstun.XORMappedAddress
			if err := mapped.GetFrom(resp); err != nil {
				t.Fatal(err)
			}
			if resp.Type != pionstun.BindingSuccess || resp.TransactionID != req.TransactionID ||
				!mapped.IP.Equal(src.IP) || mapped.Port != src.Port {
				t.Fatalf("response %v maps %v, want %v", resp, mapped, src)
			}
		})
	}
}

func TestRespondRejectsInvalidFingerprints(t *testing.T) {
	src := &net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5}
	unknown := pionstun.RawAttribute{Type: 0x0030}
	mismatched := func(attrs ...pionstun.Setter) []byte {
		setters := append([]pionstun.Setter{pionstun.TransactionID, pionstun.BindingRequest}, attrs...)
		req := pionstun.MustBuild(append(setters, pionstun.Fingerprint)...)
		req.Raw[len(req.Raw)-1] ^= 1
		return req.Raw
	}

	// A checksum over the datagram prefix must fail if it differs from
	// the checksum at the end of the declared STUN message.
	txID := pionstun.NewTransactionIDSetter([pionstun.TransactionIDSize]byte{1})
	trailing := pionstun.MustBuild(txID, pionstun.BindingRequest, pionstun.Fingerprint)
	checksumStart := len(trailing.Raw) - 4
	binary.BigEndian.PutUint32(trailing.Raw[checksumStart:], pionstun.FingerprintValue(trailing.Raw[:checksumStart]))
	withTrailingBytes := append(trailing.Raw, make([]byte, 4)...)

	// The checker assumes the fingerprint is last. Use a value that
	// matches its checksum calculation even though another attribute follows.
	misplaced := pionstun.MustBuild(txID, pionstun.BindingRequest, pionstun.Fingerprint, unknown)
	checksumStart = len(misplaced.Raw) - 8
	binary.BigEndian.PutUint32(misplaced.Raw[checksumStart:], pionstun.FingerprintValue(misplaced.Raw[:checksumStart]))

	for name, raw := range map[string][]byte{
		"checksum mismatch": mismatched(),
		"checksum mismatch with unknown required attribute": mismatched(unknown),
		"malformed": pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest,
			pionstun.RawAttribute{Type: pionstun.AttrFingerprint, Value: []byte{1, 2, 3}}).Raw,
		"duplicate": pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest,
			pionstun.Fingerprint, pionstun.Fingerprint).Raw,
		"misplaced":                     misplaced.Raw,
		"checksum using trailing bytes": withTrailingBytes,
	} {
		t.Run(name, func(t *testing.T) {
			if raw, err := Respond(raw, src); err == nil || raw != nil {
				t.Fatalf("Respond returned %d bytes and error %v, want an error and no response", len(raw), err)
			}
		})
	}
}

func TestUnknownRequiredAttributesGet420(t *testing.T) {
	src := &net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5}
	build := func(types ...pionstun.AttrType) *pionstun.Message {
		setters := []pionstun.Setter{pionstun.TransactionID, pionstun.BindingRequest}
		for _, at := range types {
			at := at
			setters = append(setters, pionstun.RawAttribute{Type: at, Value: []byte{1, 2, 3, 4}})
		}
		setters = append(setters, pionstun.Fingerprint)
		return pionstun.MustBuild(setters...)
	}

	req := build(0x0030, 0x8030, 0x0031)
	raw, err := Respond(req.Raw, src)
	if err != nil {
		t.Fatal(err)
	}
	m := &pionstun.Message{Raw: raw}
	if err := m.Decode(); err != nil {
		t.Fatal(err)
	}
	var code pionstun.ErrorCodeAttribute
	var unknown pionstun.UnknownAttributes
	if m.Type != pionstun.BindingError || m.TransactionID != req.TransactionID ||
		code.GetFrom(m) != nil || code.Code != pionstun.CodeUnknownAttribute ||
		unknown.GetFrom(m) != nil || len(unknown) != 2 || unknown[0] != 0x0030 || unknown[1] != 0x0031 ||
		!m.Contains(pionstun.AttrFingerprint) || pionstun.Fingerprint.Check(m) != nil {
		t.Fatalf("bad error response %v code %v unknown %v", m, code, unknown)
	}

	for name, r := range map[string]*pionstun.Message{
		"plain":          build(),
		"optional only":  build(0x8030),
		"known required": build(pionstun.AttrUsername),
	} {
		raw, err := Respond(r.Raw, src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m := &pionstun.Message{Raw: raw}
		var xor pionstun.XORMappedAddress
		if err := m.Decode(); err != nil || m.Type != pionstun.BindingSuccess || xor.GetFrom(m) != nil {
			t.Fatalf("%s: bad response %v %v", name, m, err)
		}
	}
}

func TestUnknownRequiredErrorUsesByteBudget(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// A budget below one error response and almost no refill.
	s := New(slog.New(slog.NewJSONHandler(io.Discard, nil)), 1, 10)
	startTestServer(t, s, pc)
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	req := pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest,
		pionstun.RawAttribute{Type: 0x0030, Value: []byte{1, 2, 3, 4}}, pionstun.Fingerprint)
	if _, err := client.WriteTo(req.Raw, pc.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, _, err := client.ReadFrom(make([]byte, 1500)); err == nil {
		t.Fatalf("error reply of %d bytes sent over the budget", n)
	}
	// The read timeout does not synchronize with the server's counter
	// updates, so wait for the completed outcome before asserting totals.
	if reqs, resps, limited := waitForOutcomes(s.Stats, 1, 5*time.Second); reqs != 1 || resps != 0 || limited != 1 {
		t.Fatalf("requests %d, responses %d, limited %d", reqs, resps, limited)
	}
}

// RFC 8489 section 9: attributes after MESSAGE-INTEGRITY (or after
// MESSAGE-INTEGRITY-SHA256 when MESSAGE-INTEGRITY is absent) are ignored,
// so an unknown required attribute there must not trigger a 420.
func TestUnknownRequiredAfterIntegrityBoundaryIgnored(t *testing.T) {
	src := &net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5}
	unknownAttr := pionstun.RawAttribute{Type: 0x0030, Value: []byte{1, 2, 3, 4}}
	integrity := pionstun.RawAttribute{Type: pionstun.AttrMessageIntegrity, Value: make([]byte, 20)}
	integritySHA256 := pionstun.RawAttribute{Type: pionstun.AttrMessageIntegritySHA256, Value: make([]byte, 32)}

	for name, tc := range map[string]struct {
		attrs   []pionstun.Setter
		wantErr bool
	}{
		"after message-integrity":                 {[]pionstun.Setter{integrity, unknownAttr}, false},
		"after integrity and sha256":              {[]pionstun.Setter{integrity, integritySHA256, unknownAttr}, false},
		"after sha256 without message-integrity":  {[]pionstun.Setter{integritySHA256, unknownAttr}, false},
		"before message-integrity":                {[]pionstun.Setter{unknownAttr, integrity}, true},
		"between message-integrity and sha256":    {[]pionstun.Setter{integrity, unknownAttr, integritySHA256}, false},
		"before sha256 without message-integrity": {[]pionstun.Setter{unknownAttr, integritySHA256}, true},
	} {
		setters := append([]pionstun.Setter{pionstun.TransactionID, pionstun.BindingRequest}, tc.attrs...)
		setters = append(setters, pionstun.Fingerprint)
		req := pionstun.MustBuild(setters...)
		raw, err := Respond(req.Raw, src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m := &pionstun.Message{Raw: raw}
		if err := m.Decode(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := pionstun.BindingSuccess
		if tc.wantErr {
			want = pionstun.BindingError
		}
		if m.Type != want {
			t.Fatalf("%s: response type %v, want %v", name, m.Type, want)
		}
	}
}
