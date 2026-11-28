// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsand "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/protos/delino/ownsand/channelinventory"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// Enough ordinary terminal sandbox records to exceed both production limits.
const largeInventoryCount = 27_000

func seedRetainedInventory(t *testing.T, a agentProc, count int) {
	t.Helper()
	for i := range count {
		id := fmt.Sprintf("01800000-0000-7000-8000-%012x", i)
		record := fmt.Sprintf(`{"sandbox_id":%q,"state":%d,"end_reason":%d,"revision":%d,"acked":false}`,
			id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER, i+1)
		if err := os.WriteFile(filepath.Join(a.stateDir, "sandboxes", id+".json"), []byte(record), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func setInventoryAgentOrigin(t *testing.T, a agentProc, origin string) {
	t.Helper()
	path := filepath.Join(a.stateDir, "agent.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	state["api_url"], err = json.Marshal(origin)
	if err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

type inventoryProbeEvent struct {
	requestParts, ackParts       int
	requestEntries, ackRevisions int
	maxRequest, maxResponse      int
	requestSeq, ackSeq           uint64
}

// A loopback Connect proxy lets the test hold the first report and the first
// acknowledgement at exact message boundaries between the real processes.
type inventoryProbe struct {
	attempts atomic.Int32
	events   chan inventoryProbeEvent
	resume   chan struct{}
	upstream ownsandv1connect.AgentServiceClient
}

func startInventoryProbe(t *testing.T, upstreamURL string) (*inventoryProbe, string) {
	t.Helper()
	target, err := url.Parse(upstreamURL)
	if err != nil {
		t.Fatal(err)
	}
	var serverProtocols, clientProtocols http.Protocols
	serverProtocols.SetHTTP1(true)
	serverProtocols.SetUnencryptedHTTP2(true)
	clientProtocols.SetUnencryptedHTTP2(true)
	upstream := &http.Transport{Protocols: &clientProtocols}
	p := &inventoryProbe{
		events: make(chan inventoryProbeEvent), resume: make(chan struct{}),
		upstream: ownsandv1connect.NewAgentServiceClient(&http.Client{Transport: upstream}, upstreamURL,
			connect.WithReadMaxBytes(channelinventory.MaxResponseBytes)),
	}
	mux := http.NewServeMux()
	mux.Handle(ownsandv1connect.AgentServiceChannelProcedure,
		connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure, p.channel,
			connect.WithReadMaxBytes(channelinventory.MaxRequestBytes)))
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = upstream
	mux.Handle("/", proxy)
	lis, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: mux, Protocols: &serverProtocols, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(func() {
		_ = server.Close()
		upstream.CloseIdleConnections()
	})
	return p, "http://" + lis.Addr().String()
}

func (p *inventoryProbe) pause(ctx context.Context, event inventoryProbeEvent) error {
	select {
	case p.events <- event:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-p.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *inventoryProbe) channel(ctx context.Context, agent *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
	attempt := p.attempts.Add(1)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := p.upstream.Channel(ctx)
	server.RequestHeader().Set("Authorization", agent.RequestHeader().Get("Authorization"))

	capability, err := agent.Receive()
	if err != nil {
		return err
	}
	if err := server.Send(capability); err != nil {
		return err
	}
	cfg, err := server.Receive()
	if err != nil {
		return err
	}
	if err := agent.Send(cfg); err != nil {
		return err
	}

	var event inventoryProbeEvent
	for {
		req, err := agent.Receive()
		if err != nil {
			return err
		}
		if err := server.Send(req); err != nil {
			return err
		}
		part := req.GetEnvelope().GetInventoryReportPart()
		if part == nil {
			continue
		}
		event.requestParts++
		event.requestEntries += channelinventory.ReportEntryCount(part.GetReport())
		event.maxRequest = max(event.maxRequest, proto.Size(req))
		event.requestSeq = part.GetReport().GetReportSequence()
		if attempt == 1 {
			// The server handles both messages in receive order. The
			// heartbeat reply confirms that it has staged the first part.
			if err := server.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
				Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: 1}},
			}}); err != nil {
				return err
			}
			resp, err := server.Receive()
			if err != nil {
				return err
			}
			if resp.GetEnvelope().GetHeartbeatAck().GetSequence() != 1 {
				return fmt.Errorf("unexpected response to incomplete inventory: %T", resp.GetEnvelope().GetMessage())
			}
			if err := p.pause(ctx, event); err != nil {
				return err
			}
			return connect.NewError(connect.CodeUnavailable, errors.New("test interrupted the inventory report"))
		}
		if part.GetComplete() {
			break
		}
	}
	for {
		resp, err := server.Receive()
		if err != nil {
			return err
		}
		if err := agent.Send(resp); err != nil {
			return err
		}
		part := resp.GetEnvelope().GetInventoryAckPart()
		if part == nil {
			continue
		}
		event.ackParts++
		event.ackRevisions += len(part.GetAck().GetSandboxes())
		event.maxResponse = max(event.maxResponse, proto.Size(resp))
		event.ackSeq = part.GetAck().GetReportSequence()
		if event.ackParts == 1 {
			if err := confirmAgentReadPartialAck(agent); err != nil {
				return err
			}
		}
		if event.ackParts == 1 || part.GetComplete() {
			if err := p.pause(ctx, event); err != nil {
				return err
			}
		}
		if part.GetComplete() {
			go func() {
				defer cancel()
				for {
					req, err := agent.Receive()
					if err != nil || server.Send(req) != nil {
						return
					}
				}
			}()
		}
	}
}

// The agent handles channel responses in order. Its revocation reply proves
// it consumed the partial acknowledgement before the test checks the files.
func confirmAgentReadPartialAck(agent *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
	const marker = "01800000-0000-7000-8000-000000000000"
	err := agent.Send(&ownsandv1.ChannelResponse{Envelope: &ownsandv1.AgentEnvelope{
		Message: &ownsandv1.AgentEnvelope_SessionRevocation{SessionRevocation: &ownsandv1.SessionRevocation{
			RevocationId: marker, Target: &ownsandv1.SessionRevocation_SessionId{SessionId: marker},
		}},
	}})
	for err == nil {
		var req *ownsandv1.ChannelRequest
		req, err = agent.Receive()
		if req.GetEnvelope().GetRevocationAck().GetRevocationId() == marker {
			return nil
		}
	}
	return err
}

func (p *inventoryProbe) wait(ctx context.Context, t *testing.T) inventoryProbeEvent {
	t.Helper()
	select {
	case event := <-p.events:
		return event
	case <-ctx.Done():
		t.Fatalf("waiting for inventory transfer: %v", ctx.Err())
		return inventoryProbeEvent{}
	}
}

func (p *inventoryProbe) proceed(ctx context.Context, t *testing.T) {
	t.Helper()
	select {
	case p.resume <- struct{}{}:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestInventoryReconnectProcessRuntime(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("this scenario uses the Linux process runtime")
	}
	s := newStack(t)
	ctx := s.ctx(2 * time.Minute)
	c := s.apiKeyClient(ownsand.TransportRelay)
	create := func() *ownsand.Sandbox {
		t.Helper()
		sb, err := c.CreateSandbox(ctx, createParams())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sb.Close() })
		if info, err := sb.WaitStable(ctx); err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("starting sandbox: %v, %v", info.GetState(), err)
		}
		return sb
	}
	listed, omitted := create(), create()
	snap, err := listed.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	waitSnapshotReady(ctx, t, c, snap.GetSnapshotId())

	a := s.agents[0]
	s.killAgent(t, 0)
	pos := s.waitForAgentChannelEvent(ctx, a.deviceID, agentChannelDisconnected, 0)
	// Keep the listed sandbox and ready snapshot on disk. Remove the other
	// sandbox record so that only the complete report may end it by omission.
	if err := os.Remove(filepath.Join(a.stateDir, "sandboxes", omitted.ID()+".json")); err != nil {
		t.Fatal(err)
	}
	seedRetainedInventory(t, a, largeInventoryCount)
	probe, url := startInventoryProbe(t, s.apiURL)
	setInventoryAgentOrigin(t, a, url)
	s.restartAgent(t, 0)

	db, err := connectTestDatabase(ctx, s.databaseURL())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	revision := func(sb *ownsand.Sandbox) (ownsandv1.SandboxState, int64) {
		t.Helper()
		var state int16
		var counter int64
		if err := db.QueryRow(ctx, "SELECT agent_state, revision_counter FROM sandboxes WHERE sandbox_id = $1", sb.ID()).Scan(&state, &counter); err != nil {
			t.Fatal(err)
		}
		return ownsandv1.SandboxState(state), counter
	}
	recordCount := func() int {
		t.Helper()
		files, err := os.ReadDir(filepath.Join(a.stateDir, "sandboxes"))
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}

	first := probe.wait(ctx, t)
	if first.requestParts != 1 || first.ackParts != 0 || first.requestEntries >= largeInventoryCount {
		t.Fatalf("expected a partial report without acknowledgement, got %+v", first)
	}
	for _, sandbox := range []*ownsand.Sandbox{listed, omitted} {
		if state, _ := revision(sandbox); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("unfinished report changed state to %v", state)
		}
	}
	data, err := os.ReadFile(filepath.Join(a.stateDir, "sandboxes", listed.ID()+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var retained struct {
		Revision int64 `json:"revision"`
	}
	if err := json.Unmarshal(data, &retained); err != nil {
		t.Fatal(err)
	}
	if _, before := revision(listed); retained.Revision <= before {
		t.Fatalf("retained revision %d must be newer than the server's revision %d", retained.Revision, before)
	}
	var deviceState int16
	if err := db.QueryRow(ctx, "SELECT state FROM devices WHERE device_id = $1", a.deviceID).Scan(&deviceState); err != nil {
		t.Fatal(err)
	}
	if ownsandv1.DeviceState(deviceState) != ownsandv1.DeviceState_DEVICE_STATE_OFFLINE {
		t.Fatalf("device state during staging = %v, want OFFLINE", ownsandv1.DeviceState(deviceState))
	}
	if sb, err := c.CreateSandbox(ctx, createParams()); err == nil {
		sb.Close()
		t.Fatal("the scheduler placed a sandbox during an unfinished report")
	}
	t.Log("an incomplete report kept both stored sandbox states and left the device offline and ineligible")
	probe.proceed(ctx, t)

	partial := probe.wait(ctx, t)
	if partial.ackParts != 1 || partial.ackRevisions == 0 || partial.ackRevisions >= largeInventoryCount || partial.requestSeq == first.requestSeq {
		t.Fatalf("expected a partial acknowledgement for the replacement channel, got %+v", partial)
	}
	if got := recordCount(); got != largeInventoryCount+1 {
		t.Fatalf("partial acknowledgement retained %d sandbox records, want %d", got, largeInventoryCount+1)
	}
	probe.proceed(ctx, t)

	complete := probe.wait(ctx, t)
	if complete.requestParts < 3 || complete.ackParts < 3 || complete.requestEntries < largeInventoryCount+2 ||
		complete.ackRevisions != largeInventoryCount+1 || complete.requestSeq != complete.ackSeq ||
		complete.maxRequest > channelinventory.MaxRequestBytes || complete.maxResponse > channelinventory.MaxResponseBytes {
		t.Fatalf("unexpected completed transfer: %+v", complete)
	}
	probe.proceed(ctx, t)
	s.waitForAgentChannelEvent(ctx, a.deviceID, agentStateReport, pos)
	for recordCount() != 0 {
		select {
		case <-ctx.Done():
			t.Fatal("the agent retained sandbox records after the complete acknowledgement")
		case <-time.After(50 * time.Millisecond):
		}
	}
	if state, counter := revision(listed); state != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || counter != retained.Revision {
		t.Fatalf("listed sandbox state=%v, revision=%d, want FAILED at revision %d", state, counter, retained.Revision)
	}
	if state, _ := revision(omitted); state != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		t.Fatalf("omitted sandbox = %v, want FAILED after completion", state)
	}
	if current := waitSnapshotReady(ctx, t, c, snap.GetSnapshotId()); current.GetSnapshotId() != snap.GetSnapshotId() {
		t.Fatal("the listed snapshot was not kept")
	}
	create()
	t.Logf("reconciled %d entries in %d requests (largest %d bytes) and acknowledged %d revisions in %d responses (largest %d bytes)",
		complete.requestEntries, complete.requestParts, complete.maxRequest, complete.ackRevisions, complete.ackParts, complete.maxResponse)
}
