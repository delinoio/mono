// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// apiRequestTimeout is the default API timeout. Snapshot memory requests add
// time based on the guest memory size.
const apiRequestTimeout = 60 * time.Second

// apiResponseLimit bounds the response body that the client reads. The answers
// of the Firecracker API are far smaller.
const apiResponseLimit = 1 << 16

// apiClient calls the Firecracker API on its unix socket.
type apiClient struct {
	hc *http.Client
}

func newAPIClient(socket string) *apiClient {
	return &apiClient{hc: &http.Client{
		Timeout: apiRequestTimeout,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialSocket(ctx, socket)
		}},
	}}
}

func dialSocket(ctx context.Context, socket string) (net.Conn, error) {
	file, err := os.OpenFile(socket, unix.O_PATH|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return nil, fmt.Errorf("fcrt: not a socket: %s", socket)
	}
	var dialer net.Dialer
	return dialer.DialContext(ctx, "unix", fmt.Sprintf("/proc/self/fd/%d", file.Fd()))
}

// withTimeout returns a client on the same connections with another request
// timeout.
func (c *apiClient) withTimeout(d time.Duration) *apiClient {
	hc := *c.hc
	hc.Timeout = d
	return &apiClient{hc: &hc}
}

type apiFault struct {
	FaultMessage string `json:"fault_message"`
}

// call sends one request; body is encoded as JSON when not nil.
func (c *apiClient) call(ctx context.Context, method, path string, body any) error {
	return c.request(ctx, method, path, body, nil)
}

func (c *apiClient) request(ctx context.Context, method, path string, body, result any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://firecracker"+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("fcrt: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	// One byte more than the limit shows whether the body ends within it: a
	// reader that stops at the limit reports success for an unfinished body.
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, apiResponseLimit+1))
	if resp.StatusCode/100 != 2 {
		var f apiFault
		_ = json.Unmarshal(data, &f)
		return fmt.Errorf("fcrt: %s %s: HTTP %d: %s", method, path, resp.StatusCode, f.FaultMessage)
	}
	// A 2xx status line with a body that cannot be read to its end is not a
	// complete answer. This matters most for the readiness probe, which passes
	// no result: headers followed by a body that outlasts the readiness deadline
	// must not count as an API that is ready.
	if readErr != nil {
		return fmt.Errorf("fcrt: %s %s: read response: %w", method, path, readErr)
	}
	if len(data) > apiResponseLimit {
		return fmt.Errorf("fcrt: %s %s: response body exceeds %d bytes", method, path, apiResponseLimit)
	}
	if result != nil {
		if err := json.Unmarshal(data, result); err != nil {
			return fmt.Errorf("fcrt: %s %s: decode response: %w", method, path, err)
		}
	}
	return nil
}

// state reads the live state of a previously started microVM.
func (c *apiClient) state(ctx context.Context) (vmAPIState, error) {
	var info vmState
	if err := c.request(ctx, http.MethodGet, "/", nil, &info); err != nil {
		return "", err
	}
	switch info.State {
	case vmStateRunning, vmStatePaused:
		return info.State, nil
	default:
		return "", fmt.Errorf("fcrt: unexpected live VM state %q", info.State)
	}
}

type vmAPIState string

const (
	vmStateRunning vmAPIState = "Running"
	vmStatePaused  vmAPIState = "Paused"
	vmStateResumed vmAPIState = "Resumed"
)

// waitReady polls the API until it answers. When the wait ends without an
// answer, the error keeps the last failed probe, so a startup failure shows why
// the API never became ready. A probe that fails only because ctx ended is not
// kept: it carries no information beyond the context error.
func (c *apiClient) waitReady(ctx context.Context, exited <-chan struct{}) error {
	var lastProbe error
	for {
		err := c.call(ctx, http.MethodGet, "/", nil)
		if err == nil {
			return nil
		}
		if ctx.Err() == nil {
			lastProbe = err
		}
		select {
		case <-ctx.Done():
			if lastProbe != nil {
				return fmt.Errorf("fcrt: API socket not ready: %w (last probe: %w)", ctx.Err(), lastProbe)
			}
			return fmt.Errorf("fcrt: API socket not ready: %w", ctx.Err())
		case <-exited:
			return fmt.Errorf("fcrt: firecracker exited during start")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Request bodies of the Firecracker API.
type (
	machineConfig struct {
		VCPUCount  int32 `json:"vcpu_count"`
		MemSizeMiB int64 `json:"mem_size_mib"`
		SMT        bool  `json:"smt"`
	}
	bootSource struct {
		KernelImagePath string `json:"kernel_image_path"`
		BootArgs        string `json:"boot_args"`
	}
	drive struct {
		DriveID      string `json:"drive_id"`
		PathOnHost   string `json:"path_on_host"`
		IsRootDevice bool   `json:"is_root_device"`
		IsReadOnly   bool   `json:"is_read_only"`
	}
	networkInterface struct {
		IfaceID     string `json:"iface_id"`
		HostDevName string `json:"host_dev_name"`
	}
	vsock struct {
		GuestCID uint32 `json:"guest_cid"`
		UDSPath  string `json:"uds_path"`
	}
	action struct {
		ActionType string `json:"action_type"`
	}
	vmState struct {
		State vmAPIState `json:"state"`
	}
	snapshotCreate struct {
		SnapshotType string `json:"snapshot_type"`
		SnapshotPath string `json:"snapshot_path"`
		MemFilePath  string `json:"mem_file_path"`
	}
	memBackend struct {
		BackendType string `json:"backend_type"`
		BackendPath string `json:"backend_path"`
	}
	vsockOverride struct {
		UDSPath string `json:"uds_path"`
	}
	snapshotLoad struct {
		SnapshotPath  string         `json:"snapshot_path"`
		MemBackend    memBackend     `json:"mem_backend"`
		ResumeVM      bool           `json:"resume_vm"`
		VsockOverride *vsockOverride `json:"vsock_override,omitempty"`
		ClockRealtime bool           `json:"clock_realtime"`
	}
)
