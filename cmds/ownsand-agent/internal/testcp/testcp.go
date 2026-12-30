// SPDX-License-Identifier: FSL-1.1-ALv2

// Package testcp is an in-process fake of the control plane's
// device-facing services (AgentService and RelayAgentService) for agent
// tests. It serves Connect over HTTP/2 without TLS, like the control plane
// behind its h2c route.
package testcp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/identity"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// Token is the enrollment token that the fake accepts.
const Token = "ose_test-token"

// OrganizationID is the organization of every enrolled device.
const OrganizationID = "0192f4b6-7c3a-7def-8abc-0123456789ab"

type device struct {
	pub     ed25519.PublicKey
	removed bool
}

// Channel is one open agent channel on the fake.
type Channel struct {
	initialReport *ownsandv1.StateReport // Only the receive loop accesses this field.
	DeviceID      string
	out           chan *ownsandv1.AgentEnvelope
	done          chan struct{}
	once          sync.Once
}

// Close ends the channel from the control plane side.
func (c *Channel) Close() { c.once.Do(func() { close(c.done) }) }

func (c *Channel) enqueue(env *ownsandv1.AgentEnvelope) bool {
	// Reject a channel that was already closed before this send. If closure
	// overlaps the send, either case in the second select can still win.
	select {
	case <-c.done:
		return false
	default:
	}

	select {
	case c.out <- env:
		return true
	case <-c.done:
		return false
	}
}

// Server is the fake control plane.
type Server struct {
	ownsandv1connect.UnimplementedAgentServiceHandler
	URL      string
	t        testing.TB
	srv      *httptest.Server
	requests atomic.Int64

	mu         sync.Mutex
	devices    map[string]*device
	nonces     map[string]time.Time // nonce -> advertised expiry; see challengeLifetime.
	now        func() time.Time     // test clock for challenge expiry; nil means time.Now.
	sessions   map[string]string
	channel    *Channel
	channels   int
	received   []*ownsandv1.AgentEnvelope
	receivedAt []time.Time // receivedAt[i] is when received[i] was recorded.
	notify     chan struct{}
	AckHB      bool
	AckState   bool
	confirms   int
	authCount  int
	relayHook  func(ctx context.Context, deviceID string, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]) error
	relayCreds []string
	urlBase    string
	stallCh    bool
	stallAuth  *authenticateStall
	stallEnr   bool
	enrollKeys []ed25519.PublicKey
	// Enroll hooks; see ConsumeEnrollToken, DropNextEnrollResponse,
	// OmitNextEnrollDeviceID, OmitNextEnrollOrganizationID and HoldNextEnroll.
	singleUse    bool
	consumedKey  ed25519.PublicKey
	consumedDev  string
	dropReply    bool
	omitDeviceID bool
	omitOrgID    bool
	hold         *EnrollHold
}

// EnrollHold holds one Enroll call after it reached the fake and before the
// fake handles it.
type EnrollHold struct {
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
}

// Arrived is closed when the held Enroll call reached the fake.
func (h *EnrollHold) Arrived() <-chan struct{} { return h.arrived }

// Release lets the held call continue. It is safe to call more than once.
func (h *EnrollHold) Release() { h.once.Do(func() { close(h.release) }) }

// HoldNextEnroll makes the fake hold the next Enroll call until Release (or
// the end of the call's context). Later calls run normally.
func (s *Server) HoldNextEnroll() *EnrollHold {
	h := &EnrollHold{arrived: make(chan struct{}), release: make(chan struct{})}
	s.mu.Lock()
	s.hold = h
	s.mu.Unlock()
	// Release at the end of the test, so that a failed test does not leave
	// the handler blocked in the server's shutdown.
	s.t.Cleanup(h.Release)
	return h
}

// ConsumeEnrollToken gives the enrollment token the semantics of the
// control plane: the first Enroll call consumes it for its public key and
// creates the device, a retry with the same public key gets the same device,
// and a call with another public key is rejected.
func (s *Server) ConsumeEnrollToken() {
	s.mu.Lock()
	s.singleUse = true
	s.mu.Unlock()
}

// ConsumedEnrollDeviceID returns the ID of the device that the first Enroll
// call created after ConsumeEnrollToken. It is empty until that call
// committed.
func (s *Server) ConsumedEnrollDeviceID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.consumedDev
}

// DropNextEnrollResponse makes the fake commit the next Enroll call (it
// creates the device) and answer with an unavailable error, as a lost
// response looks to the agent. Later calls answer normally.
func (s *Server) DropNextEnrollResponse() {
	s.mu.Lock()
	s.dropReply = true
	s.mu.Unlock()
}

// OmitNextEnrollDeviceID makes the next successful Enroll response omit the
// device ID after the fake records the enrollment.
func (s *Server) OmitNextEnrollDeviceID() {
	s.mu.Lock()
	s.omitDeviceID = true
	s.mu.Unlock()
}

// OmitNextEnrollOrganizationID makes the next successful Enroll response keep
// the device ID and omit the organization ID after the fake records the
// enrollment.
func (s *Server) OmitNextEnrollOrganizationID() {
	s.mu.Lock()
	s.omitOrgID = true
	s.mu.Unlock()
}

// EnrollPublicKeys returns the public key of every Enroll call that reached
// the fake, in order, including a call that stalled.
func (s *Server) EnrollPublicKeys() []ed25519.PublicKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ed25519.PublicKey(nil), s.enrollKeys...)
}

// StallNextEnroll makes the fake accept the next Enroll call and never
// answer it. The call ends when its client gives up. Later calls answer
// normally.
func (s *Server) StallNextEnroll() {
	s.mu.Lock()
	s.stallEnr = true
	s.mu.Unlock()
}

// StallNextCreateChallenge makes the fake accept the next CreateChallenge
// call and never answer it, as a control plane does that stalls after it
// accepted the request. The call ends when its client gives up. Later calls
// answer normally.
func (s *Server) StallNextCreateChallenge() {
	s.mu.Lock()
	s.stallCh = true
	s.mu.Unlock()
}

type authenticateStall struct {
	entered chan struct{}
	stop    chan struct{}
}

// StallNextAuthenticate stalls the next Authenticate call until its client
// gives up or the test ends. It returns a channel that closes when the
// handler enters the stall. Later calls answer normally.
func (s *Server) StallNextAuthenticate() <-chan struct{} {
	stall := &authenticateStall{entered: make(chan struct{}), stop: make(chan struct{})}
	s.mu.Lock()
	s.stallAuth = stall
	s.mu.Unlock()
	// Let the handler exit before server shutdown if the client loses its context.
	s.t.Cleanup(func() { close(stall.stop) })
	return stall.entered
}

// stalled reports whether the unary call that flag guards must stall, and
// clears the flag.
func (s *Server) stalled(flag *bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := *flag
	*flag = false
	return was
}

// SetSignedURLBase makes the fake answer signed URL requests with URLs
// under base (a fake bucket).
func (s *Server) SetSignedURLBase(base string) {
	s.mu.Lock()
	s.urlBase = base
	s.mu.Unlock()
}

type channelResponseControlKey struct{}

// New starts a fake control plane.
func New(t testing.TB) *Server {
	return newServer(t, nil)
}

func newServer(t testing.TB, wrap func(http.Handler) http.Handler) *Server {
	s := &Server{t: t, devices: map[string]*device{}, nonces: map[string]time.Time{}, sessions: map[string]string{}, notify: make(chan struct{}), AckHB: true, AckState: true}
	mux := http.NewServeMux()
	agentPath, agentHandler := ownsandv1connect.NewAgentServiceHandler(s)
	mux.Handle(agentPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), channelResponseControlKey{}, http.NewResponseController(w))
		agentHandler.ServeHTTP(w, r.WithContext(ctx))
	}))
	mux.Handle(ownsandv1connect.NewRelayAgentServiceHandler(relayHandler{s}))
	handler := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		mux.ServeHTTP(w, r)
	}))
	if wrap != nil {
		handler = wrap(handler)
	}
	s.srv = httptest.NewUnstartedServer(handler)
	var p http.Protocols
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	s.srv.Config.Protocols = &p
	s.srv.Start()
	s.URL = s.srv.URL
	t.Cleanup(s.Close)
	return s
}

// RequestCount returns the number of HTTP requests, including unmatched paths.
func (s *Server) RequestCount() int64 { return s.requests.Load() }

// Close stops the server.
func (s *Server) Close() {
	s.mu.Lock()
	if s.channel != nil {
		s.channel.Close()
	}
	s.mu.Unlock()
	s.srv.CloseClientConnections()
	s.srv.Close()
}

func randomToken(prefix string) string {
	b := make([]byte, 32)
	rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// Enroll implements AgentService.
func (s *Server) Enroll(ctx context.Context, req *connect.Request[ownsandv1.EnrollRequest]) (*connect.Response[ownsandv1.EnrollResponse], error) {
	s.mu.Lock()
	s.enrollKeys = append(s.enrollKeys, append(ed25519.PublicKey(nil), req.Msg.GetPublicKey()...))
	hold := s.hold
	s.hold = nil
	s.mu.Unlock()
	if hold != nil {
		close(hold.arrived)
		select {
		case <-hold.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if s.stalled(&s.stallEnr) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if req.Msg.GetEnrollmentToken() != Token || len(req.Msg.GetPublicKey()) != ed25519.PublicKeySize {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("invalid enrollment token"))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.consumedDev
	if s.singleUse && s.consumedKey != nil {
		if !s.consumedKey.Equal(ed25519.PublicKey(req.Msg.GetPublicKey())) {
			return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("invalid enrollment token"))
		}
	} else {
		id, _ = uuidv7.NewString()
		s.devices[id] = &device{pub: req.Msg.GetPublicKey()}
		if s.singleUse {
			s.consumedKey = append(ed25519.PublicKey(nil), req.Msg.GetPublicKey()...)
			s.consumedDev = id
		}
	}
	if s.dropReply {
		s.dropReply = false
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("response lost"))
	}
	if s.omitDeviceID {
		s.omitDeviceID = false
		id = ""
	}
	orgID := OrganizationID
	if s.omitOrgID {
		s.omitOrgID = false
		orgID = ""
	}
	return connect.NewResponse(&ownsandv1.EnrollResponse{DeviceId: id, OrganizationId: orgID}), nil
}

// CreateChallenge implements AgentService.
func (s *Server) CreateChallenge(ctx context.Context, req *connect.Request[ownsandv1.CreateChallengeRequest]) (*connect.Response[ownsandv1.CreateChallengeResponse], error) {
	if s.stalled(&s.stallCh) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.devices[req.Msg.GetDeviceId()]; !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("unknown device"))
	}
	nonce := make([]byte, 32)
	rand.Read(nonce)
	expiry := s.clock().Add(challengeLifetime)
	s.nonces[string(nonce)] = expiry
	return connect.NewResponse(&ownsandv1.CreateChallengeResponse{Nonce: nonce, ExpireTime: timestamppb.New(expiry)}), nil
}

// challengeLifetime is the lifetime of a challenge nonce. It matches the
// production contract in docs/servers-ownsand-api-foundation.md.
const challengeLifetime = time.Minute

// SetNow replaces the clock that decides whether a challenge nonce has
// expired. A test uses it to cross the advertised deadline without waiting.
// A nil function restores time.Now.
func (s *Server) SetNow(now func() time.Time) {
	s.mu.Lock()
	s.now = now
	s.mu.Unlock()
}

// clock returns the current time of the challenge expiry check. The caller
// holds s.mu.
func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Server) checkSignature(deviceID string, nonce, sig []byte, purpose string) (*device, error) {
	d, ok := s.devices[deviceID]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("unknown device"))
	}
	expiry, ok := s.nonces[string(nonce)]
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("unknown nonce"))
	}
	// Like production, a nonce at or after its advertised deadline fails with
	// unauthenticated and stays unconsumed.
	if !s.clock().Before(expiry) {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("invalid or expired nonce"))
	}
	delete(s.nonces, string(nonce))
	if !ed25519.Verify(d.pub, identity.Message(purpose, nonce), sig) {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("bad signature"))
	}
	return d, nil
}

// Authenticate implements AgentService.
func (s *Server) Authenticate(ctx context.Context, req *connect.Request[ownsandv1.AuthenticateRequest]) (*connect.Response[ownsandv1.AuthenticateResponse], error) {
	s.mu.Lock()
	if stall := s.stallAuth; stall != nil {
		s.stallAuth = nil
		s.mu.Unlock()
		close(stall.entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-stall.stop:
			return nil, context.Canceled
		}
	}
	defer s.mu.Unlock()
	d, err := s.checkSignature(req.Msg.GetDeviceId(), req.Msg.GetNonce(), req.Msg.GetSignature(), identity.PurposeAuthenticate)
	if err != nil {
		return nil, err
	}
	s.authCount++
	if d.removed {
		return connect.NewResponse(&ownsandv1.AuthenticateResponse{Result: &ownsandv1.AuthenticateResponse_RemovalNotice{RemovalNotice: &ownsandv1.RemovalNotice{RemoveTime: timestamppb.Now()}}}), nil
	}
	cred := randomToken("osd_")
	s.sessions[cred] = req.Msg.GetDeviceId()
	return connect.NewResponse(&ownsandv1.AuthenticateResponse{Result: &ownsandv1.AuthenticateResponse_Session{Session: &ownsandv1.DeviceSession{
		DeviceSessionCredential: cred, ExpireTime: timestamppb.New(time.Now().Add(15 * time.Minute)), ExpiresIn: durationpb.New(15 * time.Minute), OrganizationId: OrganizationID,
	}}}), nil
}

// ConfirmRemoval implements AgentService.
func (s *Server) ConfirmRemoval(_ context.Context, req *connect.Request[ownsandv1.ConfirmRemovalRequest]) (*connect.Response[ownsandv1.ConfirmRemovalResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.checkSignature(req.Msg.GetDeviceId(), req.Msg.GetNonce(), req.Msg.GetSignature(), identity.PurposeConfirmRemoval)
	if err != nil {
		return nil, err
	}
	if !d.removed {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("device is not removed"))
	}
	delete(s.devices, req.Msg.GetDeviceId())
	s.confirms++
	return connect.NewResponse(&ownsandv1.ConfirmRemovalResponse{}), nil
}

// credential checks the bearer device session credential; each one opens
// one connection.
func (s *Server) credential(h http.Header) (string, error) {
	cred, ok := strings.CutPrefix(h.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	defer s.mu.Unlock()
	id, known := s.sessions[cred]
	if !ok || !known {
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("invalid device session credential"))
	}
	delete(s.sessions, cred)
	return id, nil
}

// Channel implements AgentService.
func (s *Server) Channel(ctx context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
	deviceID, err := s.credential(stream.RequestHeader())
	if err != nil {
		return err
	}
	ch := &Channel{DeviceID: deviceID, out: make(chan *ownsandv1.AgentEnvelope, 256), done: make(chan struct{})}
	s.mu.Lock()
	if s.channel != nil {
		s.channel.Close()
	}
	ch.out <- &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{
		StateReportPaging: &ownsandv1.StateReportPaging{MaxPageBytes: 2 << 20, MaxPages: 16, MaxSnapshots: 200_000},
	}}}
	s.channel = ch
	s.channels++
	s.mu.Unlock()
	writerDone := make(chan struct{})
	defer func() {
		ch.Close()
		select {
		case <-writerDone:
			return
		case <-time.After(100 * time.Millisecond):
		}
		// Give an unstalled writer time to exit so Connect can send the normal
		// close status. A blocked Send needs a stream write deadline to exit.
		// Join the writer before Connect finishes the HTTP response.
		if control, ok := ctx.Value(channelResponseControlKey{}).(*http.ResponseController); ok {
			_ = control.SetWriteDeadline(time.Unix(1, 0))
		}
		<-writerDone
	}()
	go func() {
		defer close(writerDone)
		for {
			select {
			case <-ch.done:
				return
			case <-ctx.Done():
				return
			case env := <-ch.out:
				if stream.Send(&ownsandv1.ChannelResponse{Envelope: env}) != nil {
					ch.Close()
					return
				}
			}
		}
	}()
	recvErr := make(chan error, 1)
	go func() {
		for {
			req, err := stream.Receive()
			if err != nil {
				recvErr <- err
				return
			}
			s.record(ch, req.GetEnvelope())
		}
	}()
	select {
	case <-ch.done:
		return connect.NewError(connect.CodeUnavailable, errors.New("channel closed by the control plane"))
	case <-recvErr:
		return nil
	case <-ctx.Done():
		return nil
	}
}

func (s *Server) record(ch *Channel, env *ownsandv1.AgentEnvelope) {
	s.mu.Lock()
	s.received = append(s.received, env)
	s.receivedAt = append(s.receivedAt, time.Now())
	close(s.notify)
	s.notify = make(chan struct{})
	ackHB, ackState, urlBase := s.AckHB, s.AckState, s.urlBase
	s.mu.Unlock()
	switch m := env.GetMessage().(type) {
	case *ownsandv1.AgentEnvelope_SignedUrlRequest:
		if urlBase != "" {
			req := m.SignedUrlRequest
			grant := &ownsandv1.SignedUrlGrant{RequestId: req.GetRequestId(), SnapshotId: req.GetSnapshotId(), Operation: req.GetOperation()}
			for _, p := range req.GetPartNumbers() {
				grant.PartUrls = append(grant.PartUrls, &ownsandv1.SignedPartUrl{PartNumber: p, Url: fmt.Sprintf("%s/%s/%d", urlBase, req.GetSnapshotId(), p), ExpireTime: timestamppb.New(time.Now().Add(15 * time.Minute))})
			}
			s.sendOn(ch, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SignedUrlGrant{SignedUrlGrant: grant}})
		}
	case *ownsandv1.AgentEnvelope_Heartbeat:
		if ackHB {
			s.sendOn(ch, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_HeartbeatAck{HeartbeatAck: &ownsandv1.HeartbeatAck{Sequence: m.Heartbeat.GetSequence()}}})
		}
	case *ownsandv1.AgentEnvelope_StateReportPage:
		if m.StateReportPage.GetPageIndex() == 0 {
			ch.initialReport = m.StateReportPage.GetReport()
		}
		if ackState && m.StateReportPage.GetFinalPage() {
			ack := &ownsandv1.StateReportAck{ReportSequence: ch.initialReport.GetReportSequence()}
			for _, e := range ch.initialReport.GetSandboxes() {
				ack.Sandboxes = append(ack.Sandboxes, &ownsandv1.SandboxUpdateAck{SandboxId: e.GetSandboxId(), Revision: e.GetRevision()})
			}
			s.sendOn(ch, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_StateAck{StateAck: &ownsandv1.StateAck{Ack: &ownsandv1.StateAck_StateReport{StateReport: ack}}}})
		}
	case *ownsandv1.AgentEnvelope_SandboxUpdate:
		if ackState {
			e := m.SandboxUpdate.GetSandbox()
			s.sendOn(ch, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_StateAck{StateAck: &ownsandv1.StateAck{Ack: &ownsandv1.StateAck_SandboxUpdate{SandboxUpdate: &ownsandv1.SandboxUpdateAck{SandboxId: e.GetSandboxId(), Revision: e.GetRevision()}}}}})
		}
	}
}

func (s *Server) sendOn(ch *Channel, env *ownsandv1.AgentEnvelope) {
	ch.enqueue(env)
}

// Send reports whether it queued an envelope on the current channel.
func (s *Server) Send(env *ownsandv1.AgentEnvelope) bool {
	ch := s.Current()
	return ch != nil && ch.enqueue(env)
}

// IssueCredential creates a device session credential without the
// challenge flow, for tests of components that only need a credential.
func (s *Server) IssueCredential(deviceID string) string {
	cred := randomToken("osd_")
	s.mu.Lock()
	s.sessions[cred] = deviceID
	s.mu.Unlock()
	return cred
}

// Current returns the current channel.
func (s *Server) Current() *Channel {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.channel
}

// Channels returns how many channels opened.
func (s *Server) Channels() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.channels
}

// Confirms returns how many removals were confirmed.
func (s *Server) Confirms() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.confirms
}

// SetAck sets whether the fake acknowledges heartbeats and state.
func (s *Server) SetAck(heartbeats, state bool) {
	s.mu.Lock()
	s.AckHB, s.AckState = heartbeats, state
	s.mu.Unlock()
}

// MarkRemoved marks a device removed: Authenticate returns the removal
// notice.
func (s *Server) MarkRemoved(deviceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.devices[deviceID]; ok {
		d.removed = true
	}
}

// Forget deletes a device record without a tombstone.
func (s *Server) Forget(deviceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.devices, deviceID)
}

// WaitFor waits until an envelope received after index from matches and
// returns it with its index. Only a match recorded no later than timeout after
// the call started counts: it is returned even when the timer fires before the
// waiter wakes, and a match recorded after that cutoff is a timeout whichever
// event wakes the waiter.
func (s *Server) WaitFor(timeout time.Duration, from int, match func(*ownsandv1.AgentEnvelope) bool) (*ownsandv1.AgentEnvelope, int) {
	cutoff := time.Now().Add(timeout)
	deadline := time.After(timeout)
	for {
		s.mu.Lock()
		if env, i := s.findLocked(from, match, cutoff); i >= 0 {
			s.mu.Unlock()
			return env, i
		}
		notify := s.notify
		s.mu.Unlock()
		select {
		case <-notify:
		case <-deadline:
			// The timer and a notification can be ready together, and select picks
			// one at random. Rescan so that a match recorded before the cutoff is
			// not lost, while a match recorded after the cutoff stays a timeout.
			s.mu.Lock()
			env, i := s.findLocked(from, match, cutoff)
			s.mu.Unlock()
			return env, i
		}
	}
}

// findLocked returns a clone of the first envelope at or after from that
// matches, with its index, or nil and -1. A non-zero cutoff skips envelopes
// recorded after it. The caller holds s.mu.
func (s *Server) findLocked(from int, match func(*ownsandv1.AgentEnvelope) bool, cutoff time.Time) (*ownsandv1.AgentEnvelope, int) {
	for i := from; i < len(s.received); i++ {
		if !cutoff.IsZero() && s.receivedAt[i].After(cutoff) {
			continue
		}
		if match(s.received[i]) {
			return proto.Clone(s.received[i]).(*ownsandv1.AgentEnvelope), i
		}
	}
	return nil, -1
}

// Received returns the number of received envelopes.
func (s *Server) Received() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.received)
}

// CommandResult waits for the result of a command.
func (s *Server) CommandResult(timeout time.Duration, commandID string) *ownsandv1.AgentCommandResult {
	env, _ := s.WaitFor(timeout, 0, func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommandResult().GetCommandId() == commandID
	})
	return env.GetCommandResult()
}

// SetRelayHandler sets the handler of RelayAgentService.Connect.
func (s *Server) SetRelayHandler(h func(ctx context.Context, deviceID string, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]) error) {
	s.mu.Lock()
	s.relayHook = h
	s.mu.Unlock()
}

// RelayCredentials returns the credentials of the relay connections.
func (s *Server) RelayCredentials() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.relayCreds...)
}

type relayHandler struct{ s *Server }

func (r relayHandler) Connect(ctx context.Context, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]) error {
	cred, _ := strings.CutPrefix(stream.RequestHeader().Get("Authorization"), "Bearer ")
	deviceID, err := r.s.credential(stream.RequestHeader())
	if err != nil {
		return err
	}
	r.s.mu.Lock()
	r.s.relayCreds = append(r.s.relayCreds, cred)
	hook := r.s.relayHook
	r.s.mu.Unlock()
	if hook == nil {
		return connect.NewError(connect.CodeUnimplemented, errors.New("no relay handler"))
	}
	return hook(ctx, deviceID, stream)
}
