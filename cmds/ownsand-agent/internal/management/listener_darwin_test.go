// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/agent"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/update"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/processrt"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestLocalSocketRequiresGrantedKernelPeer(t *testing.T) {
	// Darwin limits socket paths to 104 bytes. Keep the directory prefix
	// short even when the test runner supplies a long temporary root.
	dir, err := os.MkdirTemp("", "ipc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s")
	listener, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !authorized(peer, strconv.Itoa(os.Geteuid())) || authorized(peer, strconv.Itoa(os.Geteuid()+1)) {
		t.Fatal("peer identity mismatch")
	}
}

func TestDesktopAdmissionReachesControlPlane(t *testing.T) {
	cp := testcp.New(t)
	s := fixture(t, io.Discard)
	st, err := store.Open(s.st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	s.st = st
	s.cfg.APIURLOverride = cp.URL
	s.owner = strconv.Itoa(os.Geteuid())
	dir, err := os.MkdirTemp("", "ipc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s")
	s.listener, err = listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	s.cancel = stop
	defer s.Close()
	s.workers.Go(func() { s.serve(ctx) })
	send := func(req request) response {
		t.Helper()
		c, err := net.DialTimeout("unix", path, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(c).Encode(req); err != nil {
			t.Fatal(err)
		}
		var out response
		if err := json.NewDecoder(c).Decode(&out); err != nil || out.Error != "" {
			t.Fatalf("action %s: %v %s", req.Action, err, out.Error)
		}
		return out
	}
	send(request{Action: enroll, OrganizationID: testcp.OrganizationID, Token: testcp.Token})
	id, err := s.Identity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	client, err := cpclient.New(cp.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	// No sandbox starts in this fixture. The process runtime requires an
	// executable path even when checking only the control channel.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := processrt.New(exe, s.logger)
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New(ctx, agent.Options{Store: st, Identity: id, Control: client, Runtime: rt, Logger: s.logger, HeartbeatInterval: 50 * time.Millisecond,
		Update: update.Options{Platform: "darwin-arm64", Running: "1.0.0", Installer: update.ExecutableInstaller{Path: filepath.Join(dir, "unused")}}})
	if err != nil {
		t.Fatal(err)
	}
	s.Attach(a)
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	from := 0
	for _, action := range []action{pause, resume} {
		paused := action == pause
		if got := send(request{Action: action, OrganizationID: testcp.OrganizationID}); got.NewWorkPaused != paused {
			t.Fatalf("action %s: %+v", action, got)
		}
		got, index := cp.WaitFor(10*time.Second, from, func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetHeartbeat() != nil && e.GetHeartbeat().GetNewWorkPaused() == paused
		})
		if got == nil {
			t.Fatalf("control plane missed %s", action)
		}
		from = index + 1
	}
}
