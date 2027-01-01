// SPDX-License-Identifier: FSL-1.1-ALv2

package sandrunfake

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	v1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Guest is one dev session with its sandbox.
type Guest struct {
	clientRequestID string
	origin          string
	f               *Fake
	dev             *v1.DevSession
	files           map[string][]byte
	execs           map[string]*Exec
	order           []*Exec
	// emptyResponses counts the responses without an event that are still due.
	emptyResponses int
}

// Exec is one command of a guest. Stdout before retained was discarded.
type Exec struct {
	ID       string
	Command  []string
	Env      map[string]string
	Dir      string
	stdout   []byte
	retained int64
	exited   *v1.DevSessionExecEvent
	attaches []int64

	sequence, logEnd uint64
}

// ID returns the dev session ID.
func (g *Guest) ID() string { return g.dev.DevSessionId }

// ClientRequestID returns the key sent to SandRun on creation.
func (g *Guest) ClientRequestID() string { return g.clientRequestID }

// Label returns the label of the dev session.
func (g *Guest) Label() string { return g.dev.Label }

// State returns the state of the dev session.
func (g *Guest) State() v1.RequestState {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	return g.dev.State
}

// SetState moves the dev session to a non-terminal state.
func (g *Guest) SetState(s v1.RequestState) { g.f.locked(func() { g.set(s) }) }

// SetOnline sets the connection state of the device.
func (g *Guest) SetOnline(online bool) {
	g.f.locked(func() {
		g.dev.DeviceState = v1.DeviceState_DEVICE_STATE_OFFLINE
		if online {
			g.dev.DeviceState = v1.DeviceState_DEVICE_STATE_ONLINE
		}
	})
}

// End ends the dev session.
func (g *Guest) End(s v1.RequestState, reason v1.RequestEndReason) {
	g.f.locked(func() { g.end(s, reason) })
}

func (g *Guest) set(s v1.RequestState) {
	now := timestamppb.Now()
	g.dev.State = s
	switch s {
	case v1.RequestState_REQUEST_STATE_RUNNING:
		if g.dev.StartedAt == nil {
			g.dev.StartedAt = now
			g.dev.DeviceState = v1.DeviceState_DEVICE_STATE_ONLINE
		}
		g.dev.ResumeQueuedAt = nil
	case v1.RequestState_REQUEST_STATE_PAUSED:
		// A resume that waited too long returns to the same pause.
		if g.dev.ResumeQueuedAt == nil {
			g.dev.PausedAt = now
		}
		g.dev.ResumeQueuedAt = nil
	case v1.RequestState_REQUEST_STATE_RESUME_QUEUED:
		g.dev.ResumeQueuedAt = now
	}
}
func (g *Guest) end(s v1.RequestState, reason v1.RequestEndReason) {
	g.dev.State, g.dev.EndReason, g.dev.EndedAt = s, reason, timestamppb.Now()
	for _, e := range g.order {
		if e.exited == nil {
			e.exited = &v1.DevSessionExecEvent{Event: &v1.DevSessionExecEvent_SandboxEnded{SandboxEnded: &v1.DevSessionExecSandboxEnded{Reason: "DELETED"}}}
		}
	}
}

func (g *Guest) resolve(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	if !path.IsAbs(p) {
		p = path.Join(g.dev.WorkspacePath, p)
	}
	return p
}

// File returns the content of a guest file, or nil.
func (g *Guest) File(name string) []byte {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	return bytes.Clone(g.files[g.resolve(name)])
}

// Files returns the sorted names of the files below a directory.
func (g *Guest) Files(dir string) []string {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	var out []string
	for name := range g.files {
		if rest, ok := strings.CutPrefix(name, g.resolve(dir)+"/"); ok {
			out = append(out, rest)
		}
	}
	slices.Sort(out)
	return out
}

// SetFile replaces a guest file.
func (g *Guest) SetFile(name string, data []byte) {
	g.f.locked(func() { g.files[g.resolve(name)] = data })
}

// TakeInput waits for the first unhandled inbox file and removes it, as the
// bridge does. It returns nil when the dev session or the test ended.
func (g *Guest) TakeInput(ctx context.Context) *crew.BridgeInput {
	dir := g.resolve(".sandcrew/inbox") + "/"
	for {
		g.f.mu.Lock()
		if terminal(g.dev.State) {
			g.f.mu.Unlock()
			return nil
		}
		names := slices.Sorted(maps.Keys(g.files))
		i := slices.IndexFunc(names, func(n string) bool { return strings.HasPrefix(n, dir) })
		wait := g.f.changed
		if i >= 0 && g.dev.State == v1.RequestState_REQUEST_STATE_RUNNING {
			data := g.files[names[i]]
			var envKey string
			for _, exec := range g.order {
				if key := exec.Env[crew.BridgeControlKeyEnv]; key != "" {
					envKey = key
				}
			}
			delete(g.files, names[i])
			g.f.mu.Unlock()
			in := new(crew.BridgeInput)
			if err := protojson.Unmarshal(data, in); err != nil {
				panic("invalid inbox file")
			}
			name := strings.TrimSuffix(strings.TrimPrefix(names[i], dir), ".json")
			id, signature, signed := strings.Cut(name, ".")
			if id != in.InputId {
				panic("invalid inbox file name")
			}
			if in.RequiresControlSignature() {
				key, err := base64.RawURLEncoding.DecodeString(envKey)
				if !signed || err != nil || !crew.VerifyBridgeControlSignature(key, data, signature) {
					continue
				}
			}
			return in
		}
		g.f.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-wait:
		}
	}
}

// Execs returns the bridge execs in start order.
func (g *Guest) Execs() []*Exec {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	return slices.Clone(g.order)
}

// Forget drops an exec, as a device does that lost its processes.
func (g *Guest) Forget(e *Exec) { g.f.locked(func() { delete(g.execs, e.ID) }) }

// Attaches returns the stdout offsets of the attach calls of the exec.
func (g *Guest) Attaches(e *Exec) []int64 {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	return slices.Clone(e.attaches)
}

// StdoutSize returns the end offset of stdout.
func (g *Guest) StdoutSize(e *Exec) int64 {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	return e.retained + int64(len(e.stdout))
}

// Encode returns one bridge event line.
func Encode(ev *crew.BridgeEvent) []byte {
	raw, err := protojson.Marshal(ev)
	if err != nil {
		panic(err)
	}
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		panic(err)
	}
	out.WriteByte('\n')
	return out.Bytes()
}

// Target selects where Emit writes an event.
type Target uint8

const (
	// Both writes the guest event log and stdout, like the bridge.
	Both Target = iota
	// LogOnly writes only the guest event log.
	LogOnly
)

const eventLog = ".sandcrew/events.jsonl"

// Next returns the line that Emit would append for the event.
func (g *Guest) Next(e *Exec, ev *crew.BridgeEvent) []byte {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	_, line := g.next(e, ev)
	return line
}

func (g *Guest) next(e *Exec, ev *crew.BridgeEvent) (*crew.BridgeEvent, []byte) {
	ev = proto.CloneOf(ev)
	if ev.Time == nil {
		ev.Time = timestamppb.New(time.Now().Truncate(time.Second))
	}
	if ev.Sequence = e.sequence + 1; e.sequence == 0 {
		// A new bridge process continues an existing log.
		for _, other := range g.order {
			ev.Sequence = max(ev.Sequence, other.sequence+1)
		}
	}
	// The offset is part of the line, so repeat until it is stable.
	start := uint64(len(g.files[g.resolve(eventLog)]))
	for {
		line := Encode(ev)
		if end := start + uint64(len(line)); ev.LogEndOffset != end {
			ev.LogEndOffset = end
			continue
		}
		return ev, line
	}
}

// Emit appends events with the next sequences and returns the last one. A
// reader sees all of them at once.
func (g *Guest) Emit(e *Exec, to Target, events ...*crew.BridgeEvent) (last *crew.BridgeEvent) {
	g.f.locked(func() {
		name := g.resolve(eventLog)
		for _, ev := range events {
			var line []byte
			last, line = g.next(e, ev)
			g.files[name] = append(g.files[name], line...)
			if to == Both {
				e.stdout = append(e.stdout, line...)
			}
			e.sequence, e.logEnd = last.Sequence, last.LogEndOffset
		}
	})
	return last
}

// EmitStdoutOnly writes an event that repeats the last logged position.
func (g *Guest) EmitStdoutOnly(e *Exec, ev *crew.BridgeEvent) {
	g.f.mu.Lock()
	ev.Sequence, ev.LogEndOffset = e.sequence, e.logEnd
	g.f.mu.Unlock()
	g.Stdout(e, Encode(ev))
}

// Stdout appends raw bytes to stdout only.
func (g *Guest) Stdout(e *Exec, data []byte) {
	g.f.locked(func() { e.stdout = append(e.stdout, data...) })
}

// Log appends raw bytes to the guest event log only.
func (g *Guest) Log(data []byte) {
	g.f.locked(func() { n := g.resolve(eventLog); g.files[n] = append(g.files[n], data...) })
}

// Truncate discards retained stdout before the offset.
func (g *Guest) Truncate(e *Exec, offset int64) {
	g.f.locked(func() {
		if n := offset - e.retained; n > 0 {
			e.stdout = slices.Clone(e.stdout[n:])
			e.retained = offset
		}
	})
}

// SendEmptyResponse makes one bridge exec stream of the guest send a response
// without an event, which the SandRun contract does not allow. The open stream
// sends it next, or the next stream sends it before its first event.
func (g *Guest) SendEmptyResponse() { g.f.locked(func() { g.emptyResponses++ }) }

// takeEmptyResponse reports whether the stream of the exec sends a response
// without an event now. The caller holds the lock.
func (g *Guest) takeEmptyResponse(e *Exec) bool {
	if g.emptyResponses == 0 || !slices.Contains(e.Command, "--state-dir") {
		return false
	}
	g.emptyResponses--
	return true
}

// Exit ends the exec with an exit code.
func (g *Guest) Exit(e *Exec, code int64) {
	g.f.locked(func() {
		e.exited = &v1.DevSessionExecEvent{Event: &v1.DevSessionExecEvent_Exited{Exited: &v1.DevSessionExecExited{Status: &v1.DevSessionExecExited_ExitCode{ExitCode: code}, EndTime: timestamppb.Now()}}}
	})
}

func (f *Fake) operable(ctx context.Context, name string, header map[string][]string, org, dev string) (*Guest, Call, error) {
	c, err := f.begin(ctx, name, header, org, dev)
	if err != nil {
		return nil, c, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	g := f.devs[dev]
	if g == nil || g.dev.OrganizationId != org || g.dev.OwnerUserId != c.User || g.origin != c.Origin {
		return nil, c, connect.NewError(connect.CodeNotFound, errors.New("dev session not found"))
	}
	if g.dev.State != v1.RequestState_REQUEST_STATE_RUNNING {
		return nil, c, precondition()
	}
	return g, c, nil
}

func (f *Fake) ExecDevSession(ctx context.Context, r *connect.Request[v1.ExecDevSessionRequest], s *connect.ServerStream[v1.ExecDevSessionResponse]) error {
	g, c, err := f.operable(ctx, "ExecDevSession", r.Header(), r.Msg.OrganizationId, r.Msg.DevSessionId)
	if err != nil {
		return err
	}
	send := func(ev *v1.DevSessionExecEvent) error { return s.Send(&v1.ExecDevSessionResponse{Event: ev}) }
	if err := f.stall(send); err != nil {
		return err
	}
	if n := proto.Size(&v1.ExecDevSessionRequest{Command: r.Msg.Command, Env: r.Msg.Env, WorkingDirectory: r.Msg.WorkingDirectory}); n > 256<<10 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("command, env and working_directory are too large"))
	}
	f.mu.Lock()
	if g.execs[r.Msg.ExecId] != nil {
		f.mu.Unlock()
		return connect.NewError(connect.CodeAlreadyExists, errors.New("exec exists"))
	}
	e := &Exec{ID: r.Msg.ExecId, Command: r.Msg.Command, Env: r.Msg.Env, Dir: r.Msg.WorkingDirectory}
	g.execs[e.ID] = e
	if slices.Contains(e.Command, "--state-dir") {
		g.order = append(g.order, e)
		if f.bridge != nil {
			go f.bridge(g, e)
		}
	} else {
		e.stdout = []byte("x86_64\n")
		e.exited = &v1.DevSessionExecEvent{Event: &v1.DevSessionExecEvent_Exited{Exited: &v1.DevSessionExecExited{Status: &v1.DevSessionExecExited_ExitCode{}}}}
	}
	f.notify()
	f.mu.Unlock()
	if err := f.end(c); err != nil {
		return err
	}
	return g.follow(ctx, e, 0, send)
}

func (f *Fake) AttachDevSessionExec(ctx context.Context, r *connect.Request[v1.AttachDevSessionExecRequest], s *connect.ServerStream[v1.AttachDevSessionExecResponse]) error {
	g, _, err := f.operable(ctx, "AttachDevSessionExec", r.Header(), r.Msg.OrganizationId, r.Msg.DevSessionId)
	if err != nil {
		return err
	}
	send := func(ev *v1.DevSessionExecEvent) error { return s.Send(&v1.AttachDevSessionExecResponse{Event: ev}) }
	if err := f.stall(send); err != nil {
		return err
	}
	f.mu.Lock()
	e := g.execs[r.Msg.ExecId]
	if e != nil {
		e.attaches = append(e.attaches, r.Msg.StdoutOffset)
	}
	f.mu.Unlock()
	if e == nil {
		return connect.NewError(connect.CodeNotFound, errors.New("exec not found"))
	}
	return g.follow(ctx, e, r.Msg.StdoutOffset, send)
}

// follow sends the events of an exec from the stdout offset until it ends or
// the sandbox stops running.
func (g *Guest) follow(ctx context.Context, e *Exec, offset int64, send func(*v1.DevSessionExecEvent) error) error {
	g.f.mu.Lock()
	empty := g.takeEmptyResponse(e)
	g.f.mu.Unlock()
	if empty {
		if err := send(nil); err != nil {
			return err
		}
	}
	if err := send(&v1.DevSessionExecEvent{Event: &v1.DevSessionExecEvent_Started{Started: &v1.DevSessionExecStarted{ExecId: e.ID, StartTime: timestamppb.Now()}}}); err != nil {
		return err
	}
	g.f.mu.Lock()
	rotation := g.f.rotation
	g.f.mu.Unlock()
	for {
		g.f.mu.Lock()
		wait, state := g.f.changed, g.dev.State
		if rotation != g.f.rotation {
			g.f.mu.Unlock()
			return nil
		}
		if g.takeEmptyResponse(e) {
			g.f.mu.Unlock()
			if err := send(nil); err != nil {
				return err
			}
			continue
		}
		var ev *v1.DevSessionExecEvent
		if offset < e.retained {
			offset = e.retained
			ev = &v1.DevSessionExecEvent{Event: &v1.DevSessionExecEvent_OutputTruncated{OutputTruncated: &v1.DevSessionExecOutputTruncated{StdoutOffset: offset}}}
		} else if rest := e.stdout[min(offset-e.retained, int64(len(e.stdout))):]; len(rest) > 0 {
			rest = bytes.Clone(rest[:min(len(rest), g.f.stdoutChunkSize)])
			ev = &v1.DevSessionExecEvent{Event: &v1.DevSessionExecEvent_Stdout{Stdout: &v1.DevSessionExecOutput{Offset: offset, Data: rest}}}
			offset += int64(len(rest))
		} else if e.exited != nil {
			g.f.mu.Unlock()
			return send(e.exited)
		}
		g.f.mu.Unlock()
		if ev != nil {
			if err := send(ev); err != nil {
				return err
			}
			continue
		}
		if state == v1.RequestState_REQUEST_STATE_PAUSED {
			return connect.NewError(connect.CodeUnavailable, errors.New("the sandbox is paused"))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait:
		case <-time.After(5 * time.Second):
			if err := send(&v1.DevSessionExecEvent{Event: &v1.DevSessionExecEvent_Keepalive{Keepalive: &v1.DevSessionExecKeepalive{}}}); err != nil {
				return err
			}
		}
	}
}

func (f *Fake) ReadDevSessionFile(ctx context.Context, r *connect.Request[v1.ReadDevSessionFileRequest], s *connect.ServerStream[v1.ReadDevSessionFileResponse]) error {
	g, c, err := f.operable(ctx, "ReadDevSessionFile", r.Header(), r.Msg.OrganizationId, r.Msg.DevSessionId)
	if err != nil {
		return err
	}
	f.mu.Lock()
	full, ok := g.files[g.resolve(r.Msg.Path)]
	data := bytes.Clone(full)
	chunkSize := int64(f.fileChunkSize)
	f.mu.Unlock()
	if !ok {
		return connect.NewError(connect.CodeNotFound, errors.New("file not found"))
	}
	for offset := min(r.Msg.Offset, int64(len(data))); offset < int64(len(data)); {
		n := min(int64(len(data))-offset, chunkSize)
		if err := s.Send(&v1.ReadDevSessionFileResponse{Event: &v1.ReadDevSessionFileResponse_Chunk{Chunk: &v1.DevSessionFileChunk{Offset: offset, Data: data[offset : offset+n]}}}); err != nil {
			return err
		}
		offset += n
	}
	// The hook runs between the snapshot of the read and its end.
	if err := f.end(c); err != nil {
		return err
	}
	return s.Send(&v1.ReadDevSessionFileResponse{Event: &v1.ReadDevSessionFileResponse_End{End: &v1.DevSessionFileEnd{SizeBytes: int64(len(data))}}})
}
func (f *Fake) WriteDevSessionFile(ctx context.Context, r *connect.Request[v1.WriteDevSessionFileRequest]) (*connect.Response[v1.WriteDevSessionFileResponse], error) {
	g, c, err := f.operable(ctx, "WriteDevSessionFile", r.Header(), r.Msg.OrganizationId, r.Msg.DevSessionId)
	if err != nil {
		return nil, err
	}
	m := r.Msg
	res := &v1.WriteDevSessionFileResponse{WriteId: m.WriteId, Offset: m.Offset, Length: int64(len(m.Data)), Finished: m.Final}
	f.mu.Lock()
	partial := "\x00" + m.WriteId
	data := g.files[partial]
	if int64(len(data)) != m.Offset || len(m.Data) > 1<<20 {
		f.mu.Unlock()
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid chunk"))
	}
	data = append(data, m.Data...)
	if m.Final {
		delete(g.files, partial)
		g.files[g.resolve(m.Path)] = data
		res.SizeBytes = int64(len(data))
	} else {
		g.files[partial] = data
	}
	f.notify()
	f.mu.Unlock()
	if err := f.end(c); err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}
