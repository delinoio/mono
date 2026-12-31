// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func quiet() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

func TestVsockHandshake(t *testing.T) {
	t.Parallel()
	// The directories live directly under /tmp, not t.TempDir(), so that a
	// long TMPDIR or test name cannot shorten the normal-length control.
	tempDir := func(t *testing.T) string {
		t.Helper()
		dir, err := os.MkdirTemp("/tmp", "fc")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		return dir
	}
	t.Run("normal socket path", func(t *testing.T) {
		dir := tempDir(t)
		testVsockHandshake(t, dir, func(uintptr) string {
			return filepath.Join(dir, vsockSocket)
		})
	})
	t.Run("long socket path", func(t *testing.T) {
		// The directory alone is within maxSocketPath, and only the joined
		// socket path exceeds it.
		base := tempDir(t)
		dir := filepath.Join(base, strings.Repeat("d", maxSocketPath-len(base)-1))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		testVsockHandshake(t, dir, func(fd uintptr) string {
			return fmt.Sprintf("/proc/self/fd/%d/%s", fd, vsockSocket)
		})
	})
}

// testVsockHandshake checks the address of the vsock socket in dir, and then
// does a Dial handshake with a peer that listens on that address.
func testVsockHandshake(t *testing.T, dir string, wantPath func(dirFD uintptr) string) {
	t.Helper()
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	v := &vm{dir: dir, dirFile: f}
	if got, want := v.path(vsockSocket), wantPath(f.Fd()); got != want {
		t.Fatalf("socket path %q, want %q", got, want)
	}
	l, err := net.Listen("unix", v.path(vsockSocket))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			r := bufio.NewReader(c)
			line, _ := r.ReadString('\n')
			if line == "CONNECT 1024\n" {
				c.Write([]byte("OK 1073741824\npayload"))
			}
			// Close the accepted connection in both branches, so no
			// descriptor stays open until a finalizer closes it (see
			// TestCreateFailureReleasesVM).
			c.Close()
		}
	}()
	c, err := v.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	buf := make([]byte, 7)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "payload" {
		t.Fatalf("stream after handshake %q %v", buf, err)
	}
}

func TestVsockHandshakeAckLengthLimit(t *testing.T) {
	t.Parallel()
	const payload = "payload"
	ack := "OK " + strings.Repeat("1", 60)
	t.Run("newline at the limit preserves payload", func(t *testing.T) {
		v, _, release, _ := delayedAckPeerAfter(t, 0, ack+"\n"+payload)
		close(release)
		c, err := v.Dial(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		buf := make([]byte, len(payload))
		if _, err := io.ReadFull(c, buf); err != nil || string(buf) != payload {
			t.Fatalf("stream after handshake %q %v", buf, err)
		}
	})
	t.Run("no newline at the limit closes the connection", func(t *testing.T) {
		v, _, release, closed := delayedAckPeerAfter(t, 0, ack+"1")
		close(release)
		c, err := v.Dial(context.Background())
		if c != nil {
			c.Close()
			t.Fatal("an unterminated acknowledgement returned a connection")
		}
		if err == nil || !strings.Contains(err.Error(), "fcrt: vsock handshake: acknowledgement missing newline") {
			t.Fatalf("Dial error %v, want a handshake length error", err)
		}
		select {
		case err := <-closed:
			if err != io.EOF {
				t.Fatalf("peer read %v, want io.EOF after the dialer closed", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("peer did not see the connection close")
		}
	})
}

const vsockTestAck = "OK 1073741824\n"

// delayedAckPeer listens on the vsock socket of a new vm. Each accepted
// connection reads the CONNECT line, reports it on accepted, and then waits on
// release before it answers "OK". closed receives the result of the peer's
// read: io.EOF when the dialer closes its end, or a timeout error when it
// never does.
func delayedAckPeer(t *testing.T) (v *vm, accepted chan struct{}, release chan struct{}, closed chan error) {
	t.Helper()
	return delayedAckPeerAfter(t, 0, vsockTestAck)
}

// delayedAckPeerAfter is delayedAckPeer whose accept loop starts only after
// startDelay and sends response when released.
func delayedAckPeerAfter(t *testing.T, startDelay time.Duration, response string) (v *vm, accepted chan struct{}, release chan struct{}, closed chan error) {
	t.Helper()
	dir := t.TempDir()
	f, _ := os.Open(dir)
	t.Cleanup(func() { f.Close() })
	v = &vm{dir: dir, dirFile: f}
	l, err := net.Listen("unix", v.path(vsockSocket))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	accepted = make(chan struct{}, 1)
	release = make(chan struct{})
	closed = make(chan error, 1)
	go func() {
		time.Sleep(startDelay)
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		if _, err := r.ReadString('\n'); err != nil {
			return
		}
		accepted <- struct{}{}
		// Watch for the dialer closing its end while the acknowledgement is
		// delayed; the dialer sends nothing after the CONNECT line.
		read := make(chan error, 1)
		go func() {
			c.SetReadDeadline(time.Now().Add(5 * time.Second))
			_, err := r.ReadByte()
			read <- err
		}()
		select {
		case err := <-read:
			closed <- err
		case <-release:
			c.Write([]byte(response))
			closed <- <-read
		}
	}()
	return v, accepted, release, closed
}

func TestVsockHandshakeCancelDuringAck(t *testing.T) {
	t.Parallel()
	v, accepted, _, closed := delayedAckPeer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		c   net.Conn
		err error
	}
	done := make(chan result, 1)
	go func() {
		c, err := v.Dial(ctx)
		done <- result{c, err}
	}()
	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("peer never saw the CONNECT line")
	}
	start := time.Now()
	cancel()
	select {
	case r := <-done:
		if r.c != nil {
			r.c.Close()
			t.Fatal("a canceled dial returned a connection")
		}
		if !errors.Is(r.err, context.Canceled) {
			t.Fatalf("Dial error %v, want context.Canceled", r.err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("Dial took %v to notice the cancellation", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Dial did not return after the cancellation")
	}
	select {
	case err := <-closed:
		if err != io.EOF {
			t.Fatalf("peer read %v, want io.EOF after the dialer closed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not see the connection close")
	}
}

// manualDeadlineContext is a context that reports a deadline and expires only
// when the test calls expire, with the error context.DeadlineExceeded. A real
// timer would race the scheduling of the peer goroutine, so the test fires the
// deadline itself once it knows where the handshake is.
type manualDeadlineContext struct {
	context.Context
	deadline time.Time
	done     chan struct{}
	once     sync.Once
	mu       sync.Mutex
	err      error
}

func newManualDeadlineContext() *manualDeadlineContext {
	return &manualDeadlineContext{
		Context:  context.Background(),
		deadline: time.Now().Add(time.Hour),
		done:     make(chan struct{}),
	}
}

func (m *manualDeadlineContext) Deadline() (time.Time, bool) { return m.deadline, true }
func (m *manualDeadlineContext) Done() <-chan struct{}       { return m.done }

func (m *manualDeadlineContext) Err() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.err
}

func (m *manualDeadlineContext) expire() {
	m.once.Do(func() {
		m.mu.Lock()
		m.err = context.DeadlineExceeded
		m.mu.Unlock()
		close(m.done)
	})
}

// TestVsockHandshakeDeadlineDuringAck expires the deadline only after the peer
// reported the CONNECT line and while it withholds the acknowledgement, so the
// expiry provably happens during the acknowledgement wait whenever the peer
// goroutine runs.
func TestVsockHandshakeDeadlineDuringAck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		startDelay time.Duration
	}{
		{"prompt peer", 0},
		{"late peer", 300 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, accepted, _, closed := delayedAckPeerAfter(t, tc.startDelay, vsockTestAck)
			ctx := newManualDeadlineContext()
			type result struct {
				c   net.Conn
				err error
			}
			done := make(chan result, 1)
			go func() {
				c, err := v.Dial(ctx)
				done <- result{c, err}
			}()
			select {
			case <-accepted:
			case r := <-done:
				if r.c != nil {
					r.c.Close()
				}
				t.Fatalf("Dial returned (%v) before the peer saw the CONNECT line", r.err)
			case <-time.After(5 * time.Second):
				t.Fatal("peer never saw the CONNECT line")
			}
			// The peer holds the acknowledgement, so Dial is now waiting for it.
			ctx.expire()
			select {
			case r := <-done:
				if r.c != nil {
					r.c.Close()
					t.Fatal("a timed-out dial returned a connection")
				}
				if !errors.Is(r.err, context.DeadlineExceeded) {
					t.Fatalf("Dial error %v, want context.DeadlineExceeded", r.err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Dial did not return after the deadline expired")
			}
			select {
			case err := <-closed:
				if err != io.EOF {
					t.Fatalf("peer read %v, want io.EOF after the dialer closed", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("peer did not see the connection close")
			}
		})
	}
}

func TestVsockHandshakeCanceledBeforeDial(t *testing.T) {
	t.Parallel()
	v, _, release, _ := delayedAckPeer(t)
	close(release)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c, err := v.Dial(ctx)
	if c != nil {
		c.Close()
		t.Fatal("a canceled dial returned a connection")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Dial error %v, want context.Canceled", err)
	}
}

func TestVsockHandshakeRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f, _ := os.Open(dir)
	defer f.Close()
	v := &vm{dir: dir, dirFile: f}
	l, err := net.Listen("unix", v.path(vsockSocket))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		bufio.NewReader(c).ReadString('\n')
		c.Write([]byte("NO\n"))
	}()
	c, err := v.Dial(context.Background())
	if c != nil {
		c.Close()
		t.Fatal("a refused handshake returned a connection")
	}
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("Dial error %v, want a refusal", err)
	}
}

// TestVsockHandshakeClearsDeadline covers the Dial branch that installs its
// own socket deadline (a ctx without a deadline) and checks that Dial clears
// that deadline once the handshake succeeds. The test never sets a deadline on
// the returned connection, so a leftover deadline makes the write or the read
// time out. Dial installs one deadline for both directions, so the test checks
// each direction: a regression that clears only one of them still fails.
func TestVsockHandshakeClearsDeadline(t *testing.T) { //nolint:paralleltest // Not parallel: replaces vsockHandshakeTimeout.
	old := vsockHandshakeTimeout
	vsockHandshakeTimeout = 100 * time.Millisecond
	t.Cleanup(func() { vsockHandshakeTimeout = old })

	v, _, release, _ := delayedAckPeer(t)
	// The peer can acknowledge as soon as it reads the CONNECT line.
	close(release)
	c, err := v.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Outlive the handshake timeout, so a leftover socket deadline has expired.
	time.Sleep(3 * vsockHandshakeTimeout)
	if _, err := c.Write([]byte("x")); err != nil {
		t.Fatalf("write after the handshake timeout: %v", err)
	}
	// The peer closes its end after it reads the byte, so the read ends with
	// io.EOF unless a leftover read deadline has expired (an i/o timeout). The
	// peer's own five-second read deadline bounds the wait.
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("read after the handshake timeout: %v, want io.EOF", err)
	}
}

func TestAPIClientErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f, _ := os.Open(dir)
	defer f.Close()
	v := &vm{dir: dir, dirFile: f}
	l, err := net.Listen("unix", v.path(apiSocket))
	if err != nil {
		t.Fatal(err)
	}
	var requestsMu sync.Mutex
	var requests []string
	var rejectReadiness atomic.Bool
	var stallReadinessBody atomic.Bool
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requestsMu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path+" "+string(body))
		requestsMu.Unlock()
		if r.URL.Path == "/" && stallReadinessBody.Load() {
			// Send the headers of a successful answer, then never finish the
			// body: the client sees HTTP 200 with an unfinished response.
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/" && rejectReadiness.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(apiFault{FaultMessage: "bad request"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	go srv.Serve(l)
	defer srv.Close()
	c := newAPIClient(v.path(apiSocket))
	// Close the idle keep-alive connections of the client, so no descriptor
	// stays open until a finalizer closes it (see TestCreateFailureReleasesVM).
	defer c.hc.CloseIdleConnections()
	readyCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := c.waitReady(readyCtx, make(chan struct{})); err != nil {
		t.Fatal(err)
	}
	if err := c.call(context.Background(), http.MethodPatch, "/vm", vmState{State: "Paused"}); err != nil {
		t.Fatal(err)
	}
	if err := c.call(context.Background(), http.MethodPut, "/fail", nil); err == nil || !strings.Contains(err.Error(), "bad request") {
		t.Fatalf("fault: %v", err)
	}
	requestsMu.Lock()
	got := slices.Clone(requests)
	requestsMu.Unlock()
	if len(got) < 2 || got[len(got)-2] != `PATCH /vm {"state":"Paused"}` {
		t.Fatalf("requests %v", got)
	}

	t.Run("readiness deadline", func(t *testing.T) {
		rejectReadiness.Store(true)
		ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
		defer cancel()
		err := c.waitReady(ctx, make(chan struct{}))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waitReady error = %v, want %v", err, context.DeadlineExceeded)
		}
		if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
			t.Fatalf("waitReady error = %v, want the last probe error (HTTP 503)", err)
		}
		requestsMu.Lock()
		probed := len(requests) > len(got)
		requestsMu.Unlock()
		if !probed {
			t.Fatal("the server did not receive a readiness probe")
		}
	})

	t.Run("readiness body outlasts the deadline", func(t *testing.T) {
		rejectReadiness.Store(false)
		stallReadinessBody.Store(true)
		defer stallReadinessBody.Store(false)
		requestsMu.Lock()
		before := len(requests)
		requestsMu.Unlock()
		ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
		defer cancel()
		err := c.waitReady(ctx, make(chan struct{}))
		if err == nil {
			t.Fatal("waitReady marked the API ready although the response body never finished")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waitReady error = %v, want %v", err, context.DeadlineExceeded)
		}
		requestsMu.Lock()
		probed := len(requests) > before
		requestsMu.Unlock()
		if !probed {
			t.Fatal("the server did not receive a readiness probe")
		}
	})

	t.Run("readiness canceled before a probe fails", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := c.waitReady(ctx, make(chan struct{}))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waitReady error = %v, want %v", err, context.Canceled)
		}
		if strings.Contains(err.Error(), "last probe") {
			t.Fatalf("waitReady error = %v, want no probe text", err)
		}
	})
}

func TestGrowDisk(t *testing.T) {
	t.Parallel()
	img := filepath.Join(t.TempDir(), "disk.ext4")
	content := make([]byte, 16<<20)
	if _, err := rand.Read(content); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img, content, 0o600); err != nil {
		t.Fatal(err)
	}
	cp := img + ".copy"
	if err := copyDisk(context.Background(), img, cp); err != nil {
		t.Fatal(err)
	}
	if err := growDisk(context.Background(), cp, 64<<20); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(cp)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 64<<20 {
		t.Fatalf("size %d", len(got))
	}
	if !bytes.Equal(got[:16<<20], content) {
		t.Fatal("growDisk changed the existing image content")
	}
	for i, b := range got[16<<20:] {
		if b != 0 {
			t.Fatalf("grown region byte %d is %d, want 0", i, b)
		}
	}
	// A smaller or equal size keeps the image unchanged.
	for _, size := range []int64{1 << 20, 64 << 20} {
		if err := growDisk(context.Background(), cp, size); err != nil {
			t.Fatal(err)
		}
		after, err := os.ReadFile(cp)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, got) {
			t.Fatalf("growDisk to %d changed the image", size)
		}
	}
}

// tool finds a file system tool of the host, also in the directories that the
// PATH of a user often omits.
func tool(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{"/usr/sbin", "/sbin"} {
		if p := filepath.Join(dir, name); fileExists(p) {
			return p
		}
	}
	return name
}

// TestGrowDiskKeepsExt4Image grows a real ext4 image and checks that the
// existing bytes stay identical: the host extends the file only, and the
// guest helper grows the file system online.
func TestGrowDiskKeepsExt4Image(t *testing.T) {
	t.Parallel()
	mkfs := tool("mkfs.ext4")
	if _, err := os.Stat(mkfs); err != nil {
		t.Skip("mkfs.ext4 not installed")
	}
	img := filepath.Join(t.TempDir(), "disk.ext4")
	if err := os.WriteFile(img, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(img, 16<<20); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(mkfs, "-q", "-F", img).CombinedOutput(); err != nil {
		t.Fatalf("mkfs: %v %s", err, out)
	}
	before, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	cp := img + ".copy"
	if err := copyDisk(context.Background(), img, cp); err != nil {
		t.Fatal(err)
	}
	if err := growDisk(context.Background(), cp, 64<<20); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(cp)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 64<<20 || !bytes.Equal(after[:16<<20], before) {
		t.Fatalf("grown ext4 image size %d or content changed", len(after))
	}
}

// TestGrowDiskRunsNoFilesystemTool puts stub e2fsck, resize2fs and mkfs tools
// on PATH. growDisk must never run a file system tool on the disk image.
func TestGrowDiskRunsNoFilesystemTool(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(bin, "tool.ran")
	for _, name := range []string{"e2fsck", "resize2fs", "tune2fs", "debugfs", "mkfs.ext4"} {
		body := "#!/bin/sh\ntouch '" + marker + "'\nexit 0\n"
		writeExecutable(t, filepath.Join(bin, name), body)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	img := filepath.Join(t.TempDir(), "disk.ext4")
	if err := os.WriteFile(img, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := growDisk(context.Background(), img, 4<<20); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(img); err != nil || st.Size() != 4<<20 {
		t.Fatalf("image %v %v", st, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("growDisk ran a file system tool")
	}
}

// TestGrowDiskErrors covers a missing image and a canceled context.
func TestGrowDiskErrors(t *testing.T) {
	t.Parallel()
	if err := growDisk(context.Background(), filepath.Join(t.TempDir(), "missing"), 4<<20); err == nil {
		t.Fatal("growDisk of a missing image succeeded")
	}
	img := filepath.Join(t.TempDir(), "disk.ext4")
	if err := os.WriteFile(img, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := growDisk(ctx, img, 4<<20); !errors.Is(err, context.Canceled) {
		t.Fatalf("growDisk error %v, want context canceled", err)
	}
	st, err := os.Stat(img)
	if err != nil {
		t.Fatalf("stat the image after a canceled growDisk: %v", err)
	}
	if st.Size() != 1<<20 {
		t.Fatalf("canceled growDisk changed the image size to %d", st.Size())
	}
}

func TestFirecrackerExecutablePath(t *testing.T) {
	// The fixture prints its physical working directory (pwd -P), so resolve
	// symlinks in the temporary root once. A temp root behind a symlink (for
	// example a TMPDIR below a linked directory) would otherwise never match.
	agentDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(agentDir)
	toolsDir := filepath.Join(agentDir, "tools")
	if err := os.Mkdir(toolsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", toolsDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// The stand-in records its identity and working directory for both calls.
	// It waits for the launch record before it exits so startProcess can record
	// the real child. It does not serve the Firecracker API.
	const script = `#!/bin/sh
set -e
printf 'fixture-firecracker %s\n' "$(pwd -P)"
if [ "$1" = --version ]; then
    exit 0
fi
attempts=0
while [ ! -f launch.json ]; do
    [ "$attempts" -lt 500 ] || exit 2
    sleep 0.01
    attempts=$((attempts + 1))
done
`
	binary := filepath.Join(toolsDir, "firecracker")
	writeExecutable(t, binary, script)
	for _, tc := range []struct {
		name   string
		binary string
	}{
		{"relative", "./tools/firecracker"},
		{"absolute", binary},
		{"path", "firecracker"},
		{"missing", "./tools/missing-firecracker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := newTestRuntime(Options{Binary: tc.binary, Logger: quiet()}, func() error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			caps := r.Capabilities(t.Context())
			i := slices.IndexFunc(caps.Checks, func(check *ownsandv1.HypervisorCheck) bool {
				return check.GetCheckId() == "firecracker-binary"
			})
			if i < 0 {
				t.Fatal("missing firecracker-binary check")
			}
			check := caps.Checks[i]
			if tc.name == "missing" {
				if check.GetPassed() {
					t.Fatal("version probe accepted a missing executable")
				}
				return
			}
			if want := "fixture-firecracker " + agentDir + ";"; !check.GetPassed() || !strings.HasPrefix(check.GetDetail(), want) {
				t.Fatalf("version probe = %v, want prefix %q", check, want)
			}
			t.Log(check.GetDetail())

			for _, mode := range []string{"cold", "restore"} {
				t.Run(mode, func(t *testing.T) {
					// Resolve the per-mode directory for the same reason as agentDir:
					// the fixture logs its physical working directory.
					dir, err := filepath.EvalSymlinks(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
					dirFile, err := os.Open(dir)
					if err != nil {
						t.Fatal(err)
					}
					defer dirFile.Close()
					v := &vm{id: "sbx", dir: dir, dirFile: dirFile}
					ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
					defer cancel()
					if mode == "cold" {
						err = r.coldBoot(ctx, v, vmruntime.Spec{})
					} else {
						err = r.restoreMemory(ctx, v, &vmruntime.SnapshotSource{})
					}
					if err == nil || err.Error() != "fcrt: firecracker exited during start" {
						t.Fatalf("launch returned %v, want the fixture to exit before API readiness", err)
					}
					output, err := os.ReadFile(filepath.Join(dir, logFile))
					if err != nil {
						t.Fatal(err)
					}
					if got, want := strings.TrimSpace(string(output)), "fixture-firecracker "+dir; got != want {
						t.Fatalf("launch log = %q, want %q", got, want)
					}
					t.Log(strings.TrimSpace(string(output)))
				})
			}
		})
	}
}

// failedCheckProblems verifies that checks reports each wanted ID exactly as a
// failed check. It returns one problem per wanted ID that is missing or that
// reports a pass. A missing check is a problem in its own right: reading a
// missing entry from a map of results would give false and look like the
// expected failure.
func failedCheckProblems(checks []*ownsandv1.HypervisorCheck, want ...string) []string {
	var problems []string
	for _, id := range want {
		i := slices.IndexFunc(checks, func(c *ownsandv1.HypervisorCheck) bool { return c.GetCheckId() == id })
		switch {
		case i < 0:
			problems = append(problems, fmt.Sprintf("check %q is missing", id))
		case checks[i].GetPassed():
			problems = append(problems, fmt.Sprintf("check %q unexpectedly passed", id))
		}
	}
	return problems
}

func TestFailedCheckProblems(t *testing.T) {
	t.Parallel()
	check := func(id string, passed bool) *ownsandv1.HypervisorCheck {
		return &ownsandv1.HypervisorCheck{CheckId: id, Passed: passed}
	}
	want := []string{"firecracker-binary", "linux-base-image"}
	tests := []struct {
		name   string
		checks []*ownsandv1.HypervisorCheck
		want   []string
	}{
		{"both failed", []*ownsandv1.HypervisorCheck{check("firecracker-binary", false), check("linux-base-image", false), check("other", true)}, nil},
		{"binary missing", []*ownsandv1.HypervisorCheck{check("linux-base-image", false)}, []string{`check "firecracker-binary" is missing`}},
		{"image missing", []*ownsandv1.HypervisorCheck{check("firecracker-binary", false), check("other", true)}, []string{`check "linux-base-image" is missing`}},
		{"both missing", nil, []string{`check "firecracker-binary" is missing`, `check "linux-base-image" is missing`}},
		{"binary passed", []*ownsandv1.HypervisorCheck{check("firecracker-binary", true), check("linux-base-image", false)}, []string{`check "firecracker-binary" unexpectedly passed`}},
		{"image passed", []*ownsandv1.HypervisorCheck{check("firecracker-binary", false), check("linux-base-image", true)}, []string{`check "linux-base-image" unexpectedly passed`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := failedCheckProblems(tc.checks, want...); !slices.Equal(got, tc.want) {
				t.Fatalf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCapabilitiesWithoutFirecracker(t *testing.T) {
	t.Parallel()
	r, err := New(Options{Binary: filepath.Join(t.TempDir(), "missing"), Kernel: "/nonexistent", Rootfs: "/nonexistent", Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	caps := r.Capabilities(context.Background())
	if len(caps.GuestOSes) != 0 || len(caps.BaseImages) != 0 {
		t.Fatalf("capabilities without firecracker: %+v", caps)
	}
	if problems := failedCheckProblems(caps.Checks, "firecracker-binary", "linux-base-image"); len(problems) > 0 {
		t.Fatalf("capability checks: %s", strings.Join(problems, "; "))
	}
	_, err = r.Create(context.Background(), vmruntime.Spec{SandboxID: "x", Dir: t.TempDir(), GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS})
	if err == nil {
		t.Fatal("windows guest accepted")
	}
	_, err = r.Create(context.Background(), vmruntime.Spec{SandboxID: "x", Dir: t.TempDir(), GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE, Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 128, DiskGib: 1}})
	if err == nil {
		t.Fatal("create without a base image accepted")
	}
}

// openFDs returns the open descriptors of the test process, each mapped to
// its link target.
func openFDs(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	fds := make(map[string]string, len(entries))
	for _, e := range entries {
		// The descriptor of the directory read itself is gone by now.
		if target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); err == nil {
			fds[e.Name()] = target
		}
	}
	return fds
}

// newFDs returns the descriptors in after that before does not have with the
// same target.
func newFDs(before, after map[string]string) []string {
	var added []string
	for fd, target := range after {
		if before[fd] != target {
			added = append(added, fd+" -> "+target)
		}
	}
	return added
}

// A create whose boot fails releases the VM registration and the directory
// handle: the sandbox manager calls Delete for a FAILED sandbox only to retry a
// pending failed-create cleanup, so a successful cleanup must not need it.
func TestCreateFailureReleasesVM(t *testing.T) { //nolint:paralleltest // Not parallel: compares all open file descriptors in the process.
	// Keep the process alive until startProcess records its identity. Write
	// the marker beside the VM directory so it survives cleanup.
	bin := writeFakeFirecracker(t, `set -e
attempts=0
while [ ! -f launch.json ]; do
	[ "$attempts" -lt 500 ] || exit 2
	sleep 0.01
	attempts=$((attempts + 1))
done
: > ../firecracker-exited
exit 1`)
	img := t.TempDir()
	kernel, rootfs := filepath.Join(img, "vmlinux"), filepath.Join(img, "rootfs.ext4")
	for _, p := range []string{kernel, rootfs} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := newTestRuntime(Options{Binary: bin, Kernel: kernel, Rootfs: rootfs, Logger: quiet()}, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	before := openFDs(t)
	for i := 0; i < 3; i++ {
		attemptDir := t.TempDir()
		dir := filepath.Join(attemptDir, "vm")
		vm, err := r.Create(t.Context(), vmruntime.Spec{
			SandboxID:   "x",
			Dir:         dir,
			GuestOS:     ownsandv1.GuestOs_GUEST_OS_LINUX,
			NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
			Resources:   &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 128, DiskGib: 1},
		})
		if vm != nil || err == nil || err.Error() != "fcrt: firecracker exited during start" {
			t.Fatalf("create %d = %v, %v, want nil VM and Firecracker startup error", i+1, vm, err)
		}
		if _, err := os.Stat(filepath.Join(attemptDir, "firecracker-exited")); err != nil {
			t.Fatalf("create %d: Firecracker exit marker missing: %v", i+1, err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("VM directory kept: %v", err)
		}
		r.mu.Lock()
		n := len(r.vms)
		r.mu.Unlock()
		if n != 0 {
			t.Fatalf("create %d: %d failed VMs still registered", i+1, n)
		}
	}
	// A leak adds descriptors. The test compares the descriptors and not
	// their count, because descriptors of earlier tests in the same process
	// can close meanwhile. It waits briefly for descriptors that close
	// asynchronously.
	deadline := time.Now().Add(5 * time.Second)
	for {
		added := newFDs(before, openFDs(t))
		if len(added) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("descriptors opened by failed creates are still open: %v", added)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The runtime runs the startup clean-up once and then the network policy
// refresh loop of its manager, and stops the loop on Close. The test passes
// an in-memory clean-up and a manager without attachments, so it never
// reaches the live host network, whatever the capabilities of the test
// process are. Never call New here: with CAP_NET_ADMIN it would delete the
// tap devices and the nftables table of the host.
func TestRuntimeRunsNetworkRefresh(t *testing.T) {
	t.Parallel()
	cleanups := 0
	r, err := newTestRuntime(Options{Binary: filepath.Join(t.TempDir(), "missing"), Network: netpolicy.NewManager(quiet()), Logger: quiet()}, func() error {
		cleanups++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if cleanups != 1 {
		t.Fatalf("startup clean-up ran %d times, want 1", cleanups)
	}
	if r.refreshDone == nil {
		t.Fatal("refresh loop not started")
	}
	select {
	case <-r.refreshDone:
		t.Fatal("refresh loop ended before Close")
	default:
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.refreshDone:
	default:
		t.Fatal("refresh loop still runs after Close")
	}
}

// CleanupHost, which the device removal calls, runs the host network
// clean-up of the runtime again and returns its error. The test passes an
// in-memory clean-up and never reaches the live host network.
func TestRuntimeCleanupHostRunsHostCleanup(t *testing.T) {
	t.Parallel()
	cleanups := 0
	fail := errors.New("delete nftables table inet ownsand: simulated")
	var result error
	r, err := newTestRuntime(Options{Binary: filepath.Join(t.TempDir(), "missing"), Network: netpolicy.NewManager(quiet()), Logger: quiet()}, func() error {
		cleanups++
		return result
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	var _ vmruntime.HostCleaner = r
	if err := r.CleanupHost(); err != nil || cleanups != 2 {
		t.Fatalf("CleanupHost = %v after %d clean-ups, want nil after 2 (startup and removal)", err, cleanups)
	}
	result = fail
	if err := r.CleanupHost(); !errors.Is(err, fail) {
		t.Fatalf("CleanupHost = %v, want the clean-up failure", err)
	}
}

// Without a network manager the startup skips the clean-up and the refresh
// loop.
func TestRuntimeWithoutNetworkSkipsCleanupAndRefresh(t *testing.T) {
	t.Parallel()
	cleanups := 0
	r, err := newTestRuntime(Options{Binary: filepath.Join(t.TempDir(), "missing"), Logger: quiet()}, func() error {
		cleanups++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if cleanups != 0 {
		t.Fatalf("startup clean-up ran %d times without a network manager, want 0", cleanups)
	}
	if err := r.CleanupHost(); err != nil || cleanups != 0 {
		t.Fatalf("CleanupHost without a network manager = %v after %d clean-ups, want nil after 0", err, cleanups)
	}
	if r.refreshDone != nil || r.stopRefresh != nil {
		t.Fatal("refresh loop started without a network manager")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

// stubOutbound builds a runtime with a network manager (never started) and
// stubbed capability and executable lookups.
func stubOutbound(t *testing.T, netAdmin bool, present ...string) *Runtime {
	t.Helper()
	r := &Runtime{
		opts:        Options{Binary: filepath.Join(t.TempDir(), "missing"), Kernel: "/nonexistent", Rootfs: "/nonexistent", Network: netpolicy.NewManager(quiet()), Logger: quiet()},
		logger:      quiet(),
		vms:         map[string]*vm{},
		hasNetAdmin: func() bool { return netAdmin },
		lookPath: func(name string) (string, error) {
			for _, p := range present {
				if p == name {
					return "/bin/" + name, nil
				}
			}
			return "", exec.ErrNotFound
		},
	}
	return r
}

func outboundCheck(t *testing.T, r *Runtime) (bool, string) {
	t.Helper()
	for _, c := range r.Capabilities(context.Background()).Checks {
		if c.GetCheckId() == "outbound-network" {
			return c.GetPassed(), c.GetDetail()
		}
	}
	t.Fatal("no outbound-network check")
	return false, ""
}

// outboundNeedsPrefix is the fixed text that precedes the reason in the
// OUTBOUND capability detail and in the OUTBOUND create error.
const outboundNeedsPrefix = "OUTBOUND sandboxes need CAP_NET_ADMIN, ip and nft: "

func TestOutboundNetworkReportsMissingTools(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		admin   bool
		present []string
		ok      bool
		detail  string
	}{
		{"all present", true, []string{"ip", "nft"}, true, ""},
		{"missing nft", true, []string{"ip"}, false, "missing executables: nft"},
		{"missing ip", true, []string{"nft"}, false, "missing executables: ip"},
		{"missing both", true, nil, false, "missing executables: ip, nft"},
		{"missing capability", false, []string{"ip", "nft"}, false, "CAP_NET_ADMIN is missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, detail := outboundCheck(t, stubOutbound(t, tc.admin, tc.present...))
			if ok != tc.ok {
				t.Fatalf("passed=%v detail=%q, want passed=%v", ok, detail, tc.ok)
			}
			if tc.ok {
				return
			}
			// The failure detail names every tool in its fixed prefix, so
			// compare only the reason after the prefix: a substring match
			// would accept a detail that blames the wrong tool.
			reason, found := strings.CutPrefix(detail, outboundNeedsPrefix)
			if !found || reason != tc.detail {
				t.Fatalf("detail=%q, want prefix %q and reason %q", detail, outboundNeedsPrefix, tc.detail)
			}
		})
	}
}

// A missing tool fails an OUTBOUND create at the preflight, before the VM
// directory exists; with the tools present, OUTBOUND proceeds to the later
// checks, and NONE ignores the tools.
func TestCreateOutboundPreflightChecksTools(t *testing.T) {
	t.Parallel()
	spec := func(mode ownsandv1.NetworkMode) vmruntime.Spec {
		return vmruntime.Spec{GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX, NetworkMode: mode, Dir: filepath.Join(t.TempDir(), "vm")}
	}
	s := spec(ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND)
	_, err := stubOutbound(t, true, "ip").Create(context.Background(), s)
	// The prefix names every tool, so require the exact reason after it.
	if !errors.Is(err, vmruntime.ErrUnsupported) || !strings.HasSuffix(err.Error(), outboundNeedsPrefix+"missing executables: nft") {
		t.Fatalf("outbound create with missing nft: %v", err)
	}
	if _, statErr := os.Stat(s.Dir); statErr == nil {
		t.Fatal("VM directory created before the preflight failed")
	}
	_, err = stubOutbound(t, true, "ip", "nft").Create(context.Background(), spec(ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND))
	if !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "base image") {
		t.Fatalf("outbound create with tools: %v", err)
	}
	_, err = stubOutbound(t, true).Create(context.Background(), spec(ownsandv1.NetworkMode_NETWORK_MODE_NONE))
	if !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "base image") {
		t.Fatalf("NONE create without tools: %v", err)
	}
}

func TestCreateRejectsUndersizedLinuxBaseDisk(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	kernel, rootfs := filepath.Join(dir, "vmlinux"), filepath.Join(dir, "rootfs.ext4")
	for _, path := range []string{kernel, rootfs} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(rootfs, 2<<30); err != nil {
		t.Fatal(err)
	}
	r := &Runtime{opts: Options{Kernel: kernel, Rootfs: rootfs}}
	// A path under a regular file cannot be prepared. The disk-size error
	// must occur before the runtime reaches that step.
	spec := vmruntime.Spec{
		SandboxID: "sandbox",
		GuestOS:   ownsandv1.GuestOs_GUEST_OS_LINUX,
		Dir:       filepath.Join(kernel, "vm"),
		Resources: &ownsandv1.Resources{DiskGib: 1},
	}
	vm, err := r.Create(t.Context(), spec)
	if vm != nil || !errors.Is(err, vmruntime.ErrUnsupported) ||
		!strings.Contains(err.Error(), "needs at least 2 GiB of disk (requested 1 GiB)") {
		t.Fatalf("Create = %v, %v, want the disk-size error", vm, err)
	}
}

// TestDeleteRemovesFilesOfSandboxWithoutProcess checks the idempotent file
// removal that the agent relies on at start for a sandbox that lost its VM:
// the VM directory exists, but no firecracker process or tracked VM does.
func TestDeleteRemovesFilesOfSandboxWithoutProcess(t *testing.T) {
	t.Parallel()
	vmsDir := t.TempDir()
	r := &Runtime{opts: Options{VMsDir: vmsDir}, logger: quiet(), vms: map[string]*vm{}, host: newLinuxProcs(), stopTimeout: exitTimeout}
	dir := r.vmDir("01a1fd14-c825-72ac-926c-3bd6b87a8ba5")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "disk.ext4"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // the second call checks idempotence
		if err := r.Delete(context.Background(), "01a1fd14-c825-72ac-926c-3bd6b87a8ba5"); err != nil {
			t.Fatalf("delete %d: %v", i, err)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("VM directory kept: %v", err)
	}
}

// TestCopyDiskEndsWithItsContext checks that a canceled context stops a disk
// copy and leaves no partial destination file, and that a live context copies
// the whole file, including its final partial chunk.
func TestCopyDiskEndsWithItsContext(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	// Every byte is nonzero and depends on its position, and the period of 251
	// does not divide the chunk size. A lost, zeroed or misplaced chunk or
	// tail therefore changes the content, even when the length stays right.
	want := make([]byte, 3*diskCopyChunk+5)
	for i := range want {
		want[i] = byte(i%251) + 1
	}
	if err := os.WriteFile(src, want, 0o600); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	dst := filepath.Join(dir, "dst")
	if err := copyDisk(canceled, src, dst); !errors.Is(err, context.Canceled) {
		t.Fatalf("copy on a canceled context = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial copy remains after a canceled copy: %v", err)
	}
	// A context that ends between two chunks stops the chunked copy and
	// removes the partial destination. The reflink step always fails here,
	// because a reflink-capable file system copies without chunks.
	noClone := func(*os.File, *os.File) error { return errors.New("no reflink") }
	mid, cancelMid := context.WithCancel(context.Background())
	defer cancelMid()
	chunks := 0
	partial := int64(-1)
	err := copyDiskWith(mid, src, dst, noClone, func() {
		chunks++
		if chunks != 1 {
			return
		}
		info, statErr := os.Stat(dst)
		if statErr != nil {
			t.Errorf("destination missing after the first chunk: %v", statErr)
			return
		}
		partial = info.Size()
		cancelMid()
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("copy canceled after the first chunk = %v, want context.Canceled", err)
	}
	if chunks != 1 || partial <= 0 || partial > diskCopyChunk {
		t.Fatalf("chunks = %d, partial size = %d; want one chunk written of at most %d bytes", chunks, partial, diskCopyChunk)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial copy remains after a copy canceled mid-way: %v", err)
	}
	// A context that ends after the last chunk, which leaves only the final
	// truncate to the logical size, still ends the copy and removes the
	// destination: a copy that ignored it would report success for a
	// canceled create.
	oneChunk := filepath.Join(dir, "one-chunk")
	if err := os.WriteFile(oneChunk, bytes.Repeat([]byte{7}, diskCopyChunk), 0o600); err != nil {
		t.Fatal(err)
	}
	last, cancelLast := context.WithCancel(context.Background())
	defer cancelLast()
	lastChunks := 0
	err = copyDiskWith(last, oneChunk, dst, noClone, func() {
		lastChunks++
		cancelLast()
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("copy canceled after the last chunk = %v, want context.Canceled", err)
	}
	if lastChunks != 1 {
		t.Fatalf("chunks = %d, want exactly the one chunk of the source", lastChunks)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination remains after a copy canceled after its last chunk: %v", err)
	}
	// The reflink step fails here too, so that the chunked path copies the
	// partial chunk on every file system.
	if err := copyDiskWith(context.Background(), src, dst, noClone, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("copy = %d bytes ending in %v, want the %d source bytes ending in %v",
			len(got), got[max(len(got)-5, 0):], len(want), want[len(want)-5:])
	}
}

// TestCopyDiskKeepsHolesSparse checks that a copy that is not a reflink keeps
// the logical size and the bytes of a sparse image, and does not allocate its
// holes where the file system supports sparse files.
func TestCopyDiskKeepsHolesSparse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	const size = 64 << 20
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	// Two data ranges separated by holes; the file ends with a hole.
	ranges := map[int64][]byte{
		1 << 20:  bytes.Repeat([]byte{1}, 100),
		40 << 20: bytes.Repeat([]byte{2}, diskCopyChunk+7),
	}
	for off, b := range ranges {
		if _, err := f.WriteAt(b, off); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	noClone := func(*os.File, *os.File) error { return errors.New("no reflink") }
	dst := filepath.Join(dir, "dst")
	if err := copyDiskWith(context.Background(), src, dst, noClone, nil, nil); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("copy differs from the source (%d and %d bytes)", len(got), len(want))
	}
	// The size and the bytes above are checked on every file system. The
	// allocation check depends on the file system, so it runs as a subtest that
	// skips when the source does not report its holes.
	t.Run("allocation", func(t *testing.T) {
		var srcStat, dstStat unix.Stat_t
		if err := unix.Stat(src, &srcStat); err != nil {
			t.Fatal(err)
		}
		if err := unix.Stat(dst, &dstStat); err != nil {
			t.Fatal(err)
		}
		srcAllocated := srcStat.Blocks * 512
		if srcAllocated >= size/2 {
			t.Skipf("file system does not keep sparse files (%d bytes allocated)", srcAllocated)
		}
		in, err := os.Open(src)
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		dataBytes, ok := sourceDataBytes(in.Seek, size)
		if !sparseCopyAssertable(dataBytes, ok, srcAllocated) {
			t.Skipf("file system does not report holes of the source (data extents %d bytes, reported ok=%t, %d bytes allocated)", dataBytes, ok, srcAllocated)
		}
		if dstStat.Blocks > srcStat.Blocks+2048 { // allow 1 MiB of allocation slack
			t.Fatalf("copy allocates %d blocks, source %d: holes were written", dstStat.Blocks, srcStat.Blocks)
		}
	})
}

// sparseAllocationSlack is the number of bytes by which the data extents that a
// file system reports may exceed the bytes that it allocates before the
// reporting counts as conservative.
const sparseAllocationSlack = 1 << 20

// sourceDataBytes sums the data extents that seek reports for a file of the
// given size, using SEEK_DATA and SEEK_HOLE. It returns false when the file
// system does not support them.
func sourceDataBytes(seek func(offset int64, whence int) (int64, error), size int64) (int64, bool) {
	var total int64
	for off := int64(0); off < size; {
		data, err := seek(off, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) {
			return total, true // only a hole remains
		}
		if err != nil {
			return 0, false
		}
		end, err := seek(data, unix.SEEK_HOLE)
		if err != nil || end <= data {
			return 0, false
		}
		end = min(end, size)
		total += end - data
		off = end
	}
	return total, true
}

// sparseCopyAssertable reports whether the allocation of a copy can be compared
// with the allocation of its source. The reported data extents must fit in the
// bytes that the source allocates. A file system that reports a sparse file as
// all data, such as ext2, makes the copy dense, which is correct but fails the
// comparison.
func sparseCopyAssertable(dataBytes int64, reported bool, srcAllocated int64) bool {
	return reported && dataBytes <= srcAllocated+sparseAllocationSlack
}

func TestSourceDataBytes(t *testing.T) {
	t.Parallel()
	const size = 64 << 20
	// extents is a sorted list of [start, end) data ranges, as a file system
	// that reports holes would see them.
	extents := [][2]int64{{1 << 20, 1<<20 + 4096}, {40 << 20, 40<<20 + 8192}}
	holes := func(off int64, whence int) (int64, error) {
		for _, e := range extents {
			switch whence {
			case unix.SEEK_DATA:
				if off < e[1] {
					return max(off, e[0]), nil
				}
			case unix.SEEK_HOLE:
				if off >= e[0] && off < e[1] {
					return e[1], nil
				}
			}
		}
		if whence == unix.SEEK_DATA {
			return 0, unix.ENXIO
		}
		return size, nil
	}
	conservative := func(off int64, whence int) (int64, error) {
		if whence == unix.SEEK_DATA {
			return off, nil
		}
		return size, nil
	}
	unsupported := func(int64, int) (int64, error) { return 0, unix.EINVAL }

	got, ok := sourceDataBytes(holes, size)
	if !ok || got != 4096+8192 {
		t.Fatalf("sourceDataBytes(holes) = %d, %t; want %d, true", got, ok, 4096+8192)
	}
	if !sparseCopyAssertable(got, ok, 12288) {
		t.Fatal("a source with reported holes must allow the allocation assertion")
	}
	got, ok = sourceDataBytes(conservative, size)
	if !ok || got != size {
		t.Fatalf("sourceDataBytes(conservative) = %d, %t; want %d, true", got, ok, size)
	}
	if sparseCopyAssertable(got, ok, 12288) {
		t.Fatal("a source reported as all data must skip the allocation assertion")
	}
	if got, ok = sourceDataBytes(unsupported, size); ok {
		t.Fatalf("sourceDataBytes(unsupported) = %d, %t; want ok false", got, ok)
	}
	if sparseCopyAssertable(got, ok, 0) {
		t.Fatal("an unsupported source must skip the allocation assertion")
	}
	if got, ok := sourceDataBytes(func(int64, int) (int64, error) { return 0, unix.ENXIO }, size); !ok || got != 0 {
		t.Fatalf("sourceDataBytes(all hole) = %d, %t; want 0, true", got, ok)
	}
}

// TestCopyDiskRejectsSourceThatShrinks checks that a fallback copy fails, and
// removes its partial destination, when the source becomes smaller than its
// recorded size while it is copied. The source shrinks after the first chunk,
// so a dense source ends inside a known data extent and a sparse source ends
// its extent scan on a trailing hole.
func TestCopyDiskRejectsSourceThatShrinks(t *testing.T) {
	t.Parallel()
	noClone := func(*os.File, *os.File) error { return errors.New("no reflink") }
	cases := []struct {
		name string
		// build writes the source and returns its size.
		build func(t *testing.T, src string) int64
		// shrinkTo is the size the source is truncated to after the first chunk.
		shrinkTo int64
	}{
		{
			name: "dense source ends inside a data extent",
			build: func(t *testing.T, src string) int64 {
				const size = 3*diskCopyChunk + 5
				if err := os.WriteFile(src, bytes.Repeat([]byte{7}, size), 0o600); err != nil {
					t.Fatal(err)
				}
				return size
			},
			shrinkTo: diskCopyChunk + 10,
		},
		{
			name: "sparse source ends with a hole",
			build: func(t *testing.T, src string) int64 {
				const size = 64 << 20
				f, err := os.Create(src)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if _, err := f.WriteAt(bytes.Repeat([]byte{1}, 100), 1<<20); err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(size); err != nil {
					t.Fatal(err)
				}
				return size
			},
			shrinkTo: 2 << 20,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "src")
			size := tc.build(t, src)
			dst := filepath.Join(dir, "dst")
			shrunk := false
			err := copyDiskWith(context.Background(), src, dst, noClone, func() {
				if shrunk {
					return
				}
				shrunk = true
				if err := os.Truncate(src, tc.shrinkTo); err != nil {
					t.Errorf("shrink the source: %v", err)
				}
			}, nil)
			if !shrunk {
				t.Fatalf("the source was not shrunk: no chunk was copied")
			}
			if !errors.Is(err, errDiskShrank) {
				t.Fatalf("copy of a source that shrank from %d bytes = %v, want errDiskShrank", size, err)
			}
			if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("partial copy remains after the source shrank: %v", err)
			}
		})
	}
}

func TestResolveKernelPathFollowsSymlinkBeforeDotDot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// Lexical "link/.." is root; physical "link/.." is root/real.
	real := filepath.Join(root, "real")
	deep := filepath.Join(real, "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(deep, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	lexical := filepath.Join(root, "vmlinux")
	physical := filepath.Join(real, "vmlinux")
	for _, p := range []string{lexical, physical} {
		if err := os.WriteFile(p, []byte(p), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	configured := filepath.Join(root, "link") + "/../vmlinux"
	if !fileExists(configured) {
		t.Fatal("validation rejected the configured kernel")
	}
	got, err := resolveKernelPath(configured)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(physical)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("resolved %q, want physically resolved %q", got, want)
	}
	// Relative and direct absolute paths stay unchanged.
	if got, err := resolveKernelPath(physical); err != nil || got != want {
		t.Fatalf("absolute path resolved to %q, %v; want %q", got, err, want)
	}
	rel, err := filepath.Rel(mustGetwd(t), physical)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resolveKernelPath(rel); err != nil || got != want {
		t.Fatalf("relative path resolved to %q, %v; want %q", got, err, want)
	}
	if _, err := resolveKernelPath(filepath.Join(root, "missing")); err == nil {
		t.Fatal("missing kernel resolved without error")
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

func TestCopyDiskPropagatesSyncErrorBeforeClosingDestination(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"clone", "sparse copy"} {
		t.Run(name, func(t *testing.T) {
			const data = "snapshot disk"
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
			if err := os.WriteFile(src, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			var original *os.File
			clone := func(out, in *os.File) error {
				original = out
				if name == "sparse copy" {
					return unix.EOPNOTSUPP
				}
				_, err := io.Copy(out, in)
				return err
			}
			syncFile := func(out *os.File) error {
				info, err := out.Stat()
				if out != original || err != nil || info.Size() != int64(len(data)) {
					t.Errorf("sync did not receive the original written descriptor: %v, %v", info, err)
				}
				return unix.EIO
			}
			if err := copyDiskWith(t.Context(), src, dst, clone, nil, syncFile); !errors.Is(err, unix.EIO) {
				t.Fatalf("copy error = %v, want EIO", err)
			}
			if _, err := original.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Errorf("destination descriptor remained open: %v", err)
			}
			if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("failed copy left its destination: %v", err)
			}
		})
	}
}
