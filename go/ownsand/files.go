// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// errReadGap reports a chunk that starts after the next undelivered offset.
var errReadGap = errors.New("ownsand: file chunk skipped bytes")

// errReadInvalidOffset reports a chunk whose offset is negative or whose end
// offset does not fit in an int64.
var errReadInvalidOffset = errors.New("ownsand: file chunk has an invalid offset")

// canonicalFileID matches the control plane's spelling before the SDK binds
// the ID to a relay grant. Request validation still handles invalid IDs.
func canonicalFileID(id string) string {
	if u, err := uuidv7.Parse(id); err == nil {
		return u.String()
	}
	return id
}

// ReadFile streams the guest file at path to w and returns its size. It
// generates one read_id and continues an interrupted read with the same
// read_id, path and salt from the next undelivered offset, so the caller
// never receives a byte twice or two versions of the file.
func (s *Sandbox) ReadFile(ctx context.Context, path string, w io.Writer) (int64, error) {
	readID, err := uuidv7.NewString()
	if err != nil {
		return 0, err
	}
	salt, err := relaybinding.NewSalt()
	if err != nil {
		return 0, err
	}
	base := &ownsandv1.ReadFileRequest{OrganizationId: s.org, SandboxId: s.id, ReadId: readID, Path: path, BindingSalt: salt}
	if err := validate.ReadFileRequest(base); err != nil {
		return 0, err
	}
	op := &readOp{
		s:     s,
		base:  base,
		w:     w,
		rec:   newRecovery(s.c.timing.recoveryWindow),
		grant: newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, readID, relaybinding.ReadFileDigest(base)),
	}
	return op.run(ctx)
}

// ReadFileBytes reads the guest file at path into memory.
func (s *Sandbox) ReadFileBytes(ctx context.Context, path string) ([]byte, error) {
	var buf bytes.Buffer
	if _, err := s.ReadFile(ctx, path, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FileReadParams describes a read that the caller identifies itself, for a
// program that serves one read in several calls: for example a server that
// relays a read to its own clients and continues it from an offset after its
// client's stream ended. Calls with the same ReadID read the same snapshot of
// the file (see the file transfer contract).
type FileReadParams struct {
	// ReadID is the read_id, a UUID v7 that the caller generated right
	// before the first call of the read. The SDK uses its lowercase form.
	ReadID string
	// Path is the absolute guest path. Every call of one ReadID uses the
	// same path.
	Path string
	// BindingSalt is the binding salt of the read (32 bytes). Every call of
	// one ReadID must use the same salt, because the agent compares the
	// digest of each call with the digest of the first one. Empty generates
	// a salt, which suits a read that one call serves to its end.
	BindingSalt []byte
	// Offset is the first byte that the call delivers.
	Offset int64
}

// ReadFileFrom streams the guest file of p to w from p.Offset and returns
// the file size when the read reaches the end. On an error it returns the
// next undelivered offset. If request validation fails, it returns p.Offset
// for a nonnegative offset, or zero for a negative offset. Like ReadFile,
// it continues an interrupted stream with the same read_id and salt, so w
// never receives a byte twice.
func (s *Sandbox) ReadFileFrom(ctx context.Context, p FileReadParams, w io.Writer) (int64, error) {
	id := canonicalFileID(p.ReadID)
	salt := p.BindingSalt
	if len(salt) == 0 {
		var err error
		if salt, err = relaybinding.NewSalt(); err != nil {
			return 0, err
		}
	}
	base := &ownsandv1.ReadFileRequest{OrganizationId: s.org, SandboxId: s.id, ReadId: id, Path: p.Path, BindingSalt: salt}
	check := proto.Clone(base).(*ownsandv1.ReadFileRequest)
	check.Offset = p.Offset
	if err := validate.ReadFileRequest(check); err != nil {
		return max(p.Offset, 0), err
	}
	op := &readOp{
		s:     s,
		base:  base,
		w:     w,
		next:  p.Offset,
		rec:   newRecovery(s.c.timing.recoveryWindow),
		grant: newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, id, relaybinding.ReadFileDigest(base)),
	}
	return op.run(ctx)
}

type readOp struct {
	s     *Sandbox
	base  *ownsandv1.ReadFileRequest
	w     io.Writer
	next  int64
	rec   *recovery
	grant *relayGrant
}

type readAttempt struct {
	done     bool
	size     int64
	err      error
	accepted bool
	// served reports that the agent served the read on this peer-to-peer
	// attempt: it sent a file read event (a keepalive, a chunk or the end) or
	// the accepted frame. It stays false on a relay attempt.
	served  bool
	authErr bool
}

func (op *readOp) dpErr(err error) error {
	return dataPathOperationError("read-file", op.base.GetReadId(), false, err)
}

func (op *readOp) request() *ownsandv1.ReadFileRequest {
	req := proto.Clone(op.base).(*ownsandv1.ReadFileRequest)
	req.Offset = op.next
	return req
}

func (op *readOp) run(ctx context.Context) (int64, error) {
	s := op.s
	sessionErrors := 0
	for {
		if err := ctx.Err(); err != nil {
			return op.next, err
		}
		sess, err := s.dp.route(ctx)
		if err != nil {
			return op.next, op.dpErr(err)
		}
		before := op.next
		var at readAttempt
		if sess != nil {
			at = op.p2pAttempt(ctx, sess)
		} else {
			at = op.relayAttempt(ctx)
		}
		if at.done {
			return at.size, nil
		}
		if op.next > before {
			sessionErrors = 0
		}
		if at.served {
			// The agent served this peer attempt (it sent the accepted frame
			// or a file read event), so the pre-service retry window that an
			// earlier failure started, for example a capacity rejection,
			// ended with it. Without this, the time that a quiet but healthy
			// peer attempt stays open would consume that window, and a later
			// channel failure would reach the relay with an expired window and
			// the stale failure instead of starting a fresh recovery. A failure
			// of this attempt starts a new window below. Repeated rejections
			// without service never set served and keep the original bound.
			op.rec.reset()
		}
		err = at.err
		var cb *callbackError
		if errors.As(err, &cb) {
			return op.next, cb.err
		}
		if err == errHandleClosed {
			// The handle closed while the attempt waited for the agent. Return
			// at once: callerDeadlineEnded below would wait out a near caller
			// deadline and report it instead. A context that ended keeps
			// priority.
			return op.next, closedHandleError(ctx)
		}
		if isLocalCredentialError(err) {
			if cerr := ctx.Err(); cerr != nil {
				return op.next, cerr
			}
			return op.next, op.dpErr(err)
		}
		if errors.Is(err, io.EOF) {
			if at.accepted {
				op.rec.reset()
				continue
			}
			err = errNotAccepted
		}
		if sess != nil && s.dp.handleSessionError(sess, err) {
			if cerr := ctx.Err(); cerr != nil {
				return op.next, cerr
			}
			if (at.accepted || at.served) && isRoutineSessionEnd(err) {
				// A routine session end (idle, the 1-hour expiry) or a
				// retirement (another request's interrupted send tore a
				// frame) of a read that the agent served (it sent a file
				// read event, a keepalive included, or the accepted frame)
				// shows that the operation reached the agent on its new
				// session. It is not a failure, so a slow read can outlive
				// any number of session expiries and retirements. Only
				// failed sessions (a data channel failure, an end or a
				// retirement before the agent served the read) count.
				sessionErrors = 0
				continue
			}
			sessionErrors++
			if sessionErrors > 5 {
				return op.next, op.dpErr(err)
			}
			continue
		}
		// The caller's context stays authoritative. It can end while the
		// attempt fails, so the attempt can report a status that the server
		// answered for the caller's deadline (Connect sends the deadline as a
		// timeout header, and the server's timer can fire first) or the
		// stream reset of the cancellation. classify would take such an
		// error for a terminal failure of the operation.
		if cerr := callerDeadlineEnded(ctx, err, s.c.timing.callerDeadlineSkew, nil); cerr != nil {
			return op.next, cerr
		}
		if at.authErr {
			return op.next, op.dpErr(err)
		}
		kind, delay := classify(ctx, err)
		if kind == failTerminal {
			// not_found means that the read_id expired; aborted from the
			// guest helper means that the file changed during the copy.
			return op.next, op.dpErr(err)
		}
		if kind == failDeadline {
			// Only WriteFile retries deadline_exceeded, because its retry
			// is idempotent by write_id. For a read, the status is the
			// control plane's final answer; unless the caller's own
			// deadline caused it (handled above), the operation ends with
			// it.
			return op.next, op.dpErr(err)
		}
		op.rec.fail(err)
		if sess == nil && kind != failExhausted {
			op.grant.discard()
		}
		if berr := op.rec.backoff(ctx, s.c.timing, delay); berr != nil {
			return op.next, op.dpErr(berr)
		}
	}
}

// handleEvent applies one file read event.
func (op *readOp) handleEvent(ev *ownsandv1.FileReadEvent, at *readAttempt) bool {
	switch e := ev.GetEvent().(type) {
	case *ownsandv1.FileReadEvent_Accepted:
		at.accepted = true
		op.rec.pauseClock()
	case *ownsandv1.FileReadEvent_Keepalive:
	case *ownsandv1.FileReadEvent_Chunk:
		off, data := e.Chunk.GetOffset(), e.Chunk.GetData()
		// The offset is a file byte position that the peer or relay chose, so
		// validate it before it takes part in any arithmetic. A negative
		// offset would pass the gap check below and write bytes of another
		// position, and an end offset past math.MaxInt64 would wrap around and
		// be dropped as a duplicate. The error is terminal and no byte of the
		// chunk reaches the writer.
		if off < 0 || off > math.MaxInt64-int64(len(data)) {
			at.err = fmt.Errorf("%w: chunk at %d with %d bytes", errReadInvalidOffset, off, len(data))
			return true
		}
		end := off + int64(len(data))
		if end <= op.next {
			return false
		}
		if off > op.next {
			at.err = fmt.Errorf("%w: chunk at %d, next offset %d", errReadGap, off, op.next)
			return true
		}
		chunk := data[op.next-off:]
		n, err := op.w.Write(chunk)
		if err == nil && n < len(chunk) {
			// An io.Writer must return an error for a short write. Report
			// io.ErrShortWrite so dropped bytes cannot pass the size check.
			err = io.ErrShortWrite
		}
		if err != nil {
			// The writer accepted n bytes before it failed: count them, so
			// the returned size matches the bytes that the caller holds.
			// The error ends the operation, so no retry resumes at op.next.
			if n > 0 {
				op.next += int64(min(n, len(chunk)))
			}
			at.err = &callbackError{err: err}
			return true
		}
		op.next = end
		op.rec.reset()
	case *ownsandv1.FileReadEvent_End:
		if e.End.GetSizeBytes() != op.next {
			at.err = fmt.Errorf("ownsand: file read ended at %d bytes but reported %d", op.next, e.End.GetSizeBytes())
			return true
		}
		op.rec.reset()
		at.done = true
		at.size = op.next
		return true
	}
	return false
}

func (op *readOp) p2pAttempt(ctx context.Context, sess *p2pSession) readAttempt {
	var at readAttempt
	st, err := sess.openStream(ctx, op.request())
	if err != nil {
		at.err = err
		return at
	}
	defer st.close()
	for {
		f, err := st.recvUntilHandleClose(ctx, op.s.dp.done)
		if err != nil {
			at.err = err
			return at
		}
		switch f.GetKind() {
		case ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_READ_EVENT:
			at.served = true
			if op.handleEvent(f.GetFileReadEvent(), &at) {
				return at
			}
		case ownsandv1.DataFrameKind_DATA_FRAME_KIND_REQUEST_ACCEPTED:
			at.accepted = true
			at.served = true
		case ownsandv1.DataFrameKind_DATA_FRAME_KIND_ERROR:
			at.err = errorFromDetail(f.GetError())
			return at
		}
	}
}

func (op *readOp) relayAttempt(ctx context.Context) readAttempt {
	c := op.s.c
	t := c.timing
	op.s.dp.setInUse(ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY)
	var at readAttempt
	if err := op.grant.ensure(ctx, t.relayStreamLimit+t.streamMargin, op.rec); err != nil {
		at.err, at.authErr = err, true
		return at
	}
	cutoff, expired := op.rec.streamCutoff()
	if expired {
		// The recovery window ended while the grant was renewed: start no
		// continuation.
		at.err = op.rec.deadlineErr()
		return at
	}
	actx, disarm, stop := c.stallContext(ctx, op.rec, cutoff)
	defer stop()
	defer op.grant.streamEnded()
	stream, err := c.relayFor(op.grant).ReadFile(actx, relayRequest(op.grant, op.request()))
	if err != nil {
		at.err = streamErr(actx, err, op.rec)
		return at
	}
	defer stream.Close()
	for stream.Receive() {
		if err := lateStallErr(ctx, actx); err != nil {
			at.err = err
			return at
		}
		event := stream.Msg().GetEvent()
		if err := op.rec.checkStreamFrame(ctx, event.GetAccepted() != nil); err != nil {
			at.err = err
			return at
		}
		done := op.handleEvent(event, &at)
		if at.accepted || !op.rec.inRecovery() {
			// The agent accepted the continuation, or progress ended the
			// window: the recovery budget no longer bounds the stream.
			disarm()
		}
		if done {
			return at
		}
	}
	at.err = relayStreamEndErr(ctx, actx, stream.Err(), op.rec, at.accepted)
	return at
}

// WriteOptions configures a file write.
type WriteOptions struct {
	// Mode is the file mode, for example 0o644. Zero means 0o644. It must not
	// exceed 0o7777; a larger value makes WriteFile return a validation error
	// for the field finish.mode before it sends any request. Windows guests
	// ignore it.
	Mode uint32
	// OnProgress, when set, receives the acknowledged byte count.
	OnProgress func(written int64)
}

// WriteFile uploads r to the guest file at path in chunks of at most 1 MiB,
// one acknowledged chunk at a time, and finishes the write with the last
// chunk. One byte of lookahead is enough to send a full chunk before reading
// the rest of the next chunk. It keeps the unacknowledged request and sends
// exactly that request again after a failure or a session end, on a new
// session or on the relay, before it reads more input.
//
// It generates the write_id after reading the first chunk and its lookahead
// so a slow source cannot use up the operation ID admission window. The
// write_id, binding salt and grant digest stay the same for every retry and
// later chunk.
//
// It validates the path and mode before it reads r. Before each read, it
// checks the caller's context and whether a peer-capable handle is closed.
// Cancellation after a valid acknowledgement returns the acknowledged
// count and the context error. The target file changes only after finish.
func (s *Sandbox) WriteFile(ctx context.Context, path string, r io.Reader, opts WriteOptions) (int64, error) {
	mode := opts.Mode
	if mode == 0 {
		mode = 0o644
	}
	// Validate the path and the finish fields before the SDK reads r or sends
	// anything. The write_id and the binding salt of the operation do not exist
	// yet: the real write_id is generated only when the first request is ready
	// to send (see below), so these checks use a throwaway ID and a zero salt
	// that are never sent. The first request carries no Finish, so it cannot
	// show a bad mode that only the last request would send; the copy with
	// Finish covers it.
	probeID, err := uuidv7.NewString()
	if err != nil {
		return 0, err
	}
	probe := &ownsandv1.WriteFileRequest{
		OrganizationId: s.org, SandboxId: s.id, WriteId: probeID,
		Path: path, BindingSalt: make([]byte, relaybinding.SaltSize),
	}
	if err := validate.WriteFileRequest(probe, true); err != nil {
		return 0, err
	}
	probe.Finish = &ownsandv1.WriteFileFinish{Mode: mode}
	if err := validate.WriteFileRequest(probe, true); err != nil {
		return 0, err
	}
	var (
		op   *writeOp
		salt []byte
	)

	buf := make([]byte, datapath.MaxFileChunkSize)
	var lookahead [1]byte
	var n int
	var readErr error
	var offset int64
	isFirst := true
	for {
		// The previous lookahead can leave one byte in buf and already
		// report EOF. In that case the next chunk is ready to finish.
		if readErr == nil {
			var filled int
			filled, readErr = s.readChunk(ctx, r, buf[n:])
			n += filled
		}
		if readErr != nil && readErr != io.EOF {
			return offset, readErr
		}
		last := readErr == io.EOF
		var next int
		if !last {
			// A full chunk finishes only if the source has no next byte.
			next, readErr = s.readChunk(ctx, r, lookahead[:])
			if readErr != nil && readErr != io.EOF {
				return offset, readErr
			}
			last = next == 0
		}
		if op == nil {
			// Chunk 1 and the lookahead have been read, so the first request
			// is ready to send. Generate the write_id now: the agent admits an
			// operation ID only within 15 minutes of its UUID v7 timestamp, and
			// a slow source must not use that window up before the first send.
			// The write_id, the salt and the grant digest stay the same for
			// every retry and later chunk of this operation.
			writeID, err := uuidv7.NewString()
			if err != nil {
				return offset, err
			}
			if salt, err = relaybinding.NewSalt(); err != nil {
				return offset, err
			}
			first := &ownsandv1.WriteFileRequest{OrganizationId: s.org, SandboxId: s.id, WriteId: writeID, Path: path, BindingSalt: salt}
			op = &writeOp{
				s:     s,
				id:    writeID,
				grant: newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(first)),
			}
		}
		req := &ownsandv1.WriteFileRequest{
			OrganizationId: s.org,
			SandboxId:      s.id,
			WriteId:        op.id,
			Offset:         offset,
			Data:           append([]byte(nil), buf[:n]...),
		}
		if isFirst {
			req.Path, req.BindingSalt = path, salt
		}
		if last {
			req.Finish = &ownsandv1.WriteFileFinish{SizeBytes: offset + int64(n), Mode: mode}
		}
		res, err := op.send(ctx, req)
		if err != nil {
			return offset, err
		}
		if res.GetOffset() != offset || res.GetLength() != int64(n) {
			return offset, op.dpErr(fmt.Errorf("ownsand: write result for offset %d length %d, sent offset %d length %d", res.GetOffset(), res.GetLength(), offset, n))
		}
		if !last {
			if err := op.checkNotFinished(res); err != nil {
				return offset, err
			}
		}
		offset += int64(n)
		isFirst = false
		if opts.OnProgress != nil {
			opts.OnProgress(offset)
		}
		if last {
			if err := op.checkFinish(res, req.GetFinish().GetSizeBytes()); err != nil {
				return offset, err
			}
			return offset, ctx.Err()
		}
		buf[0] = lookahead[0]
		n = next
	}
}

// FileWriteParams describes a write that the caller identifies itself, for
// a program that receives the chunks of one file in several calls (for
// example a server that relays the chunks of its own clients).
type FileWriteParams struct {
	// WriteID is the write_id, a UUID v7 that the caller generated right
	// before the first chunk of the file. The SDK uses its lowercase form.
	WriteID string
	// Path is the absolute guest target path.
	Path string
	// BindingSalt is the binding salt of the write (32 bytes). OpenFileWrite
	// copies the salt, so the caller can reuse the buffer after it returns.
	// To reopen the same write, pass the original salt value. An empty
	// slice generates a salt.
	BindingSalt []byte
}

// FileWrite is one write that the caller feeds with chunks at offsets. The
// first call through a FileWrite carries the path and the salt; the guest
// helper records the written ranges, and Finish moves the file into place
// when the ranges cover exactly [0, size). Each call sends one chunk and
// retries it after a lost response or a session end with the same request,
// like WriteFile. Calls on a FileWrite run one at a time. If a caller's
// context ends while it waits for another call, it returns the context
// error without sending a request.
type FileWrite struct {
	s     *Sandbox
	op    *writeOp
	path  string
	salt  []byte
	busy  chan struct{}
	first bool
}

// OpenFileWrite returns a FileWrite. It sends nothing; the first chunk
// starts the write in the guest.
func (s *Sandbox) OpenFileWrite(p FileWriteParams) (*FileWrite, error) {
	id := canonicalFileID(p.WriteID)
	salt := p.BindingSalt
	if len(salt) == 0 {
		var err error
		if salt, err = relaybinding.NewSalt(); err != nil {
			return nil, err
		}
	} else {
		salt = bytes.Clone(salt)
	}
	first := &ownsandv1.WriteFileRequest{OrganizationId: s.org, SandboxId: s.id, WriteId: id, Path: p.Path, BindingSalt: salt}
	if err := validate.WriteFileRequest(first, true); err != nil {
		return nil, err
	}
	return &FileWrite{
		s:     s,
		path:  p.Path,
		salt:  salt,
		busy:  make(chan struct{}, 1),
		first: true,
		op: &writeOp{
			s:     s,
			id:    id,
			grant: newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, id, relaybinding.WriteFileDigest(first)),
		},
	}, nil
}

// WriteChunk writes data (at most 1 MiB) at offset and returns the result of
// the guest helper. When the guest acknowledged the chunk but the caller
// context ended, it returns the validated response with the context error and
// leaves the first-request path and salt state unchanged.
func (fw *FileWrite) WriteChunk(ctx context.Context, offset int64, data []byte) (*ownsandv1.WriteFileResponse, error) {
	return fw.send(ctx, offset, data, nil)
}

// Finish writes the last chunk (data may be empty) at offset and finishes
// the write with the total sizeBytes and the file mode (0 means 0o644). When
// the guest acknowledged the chunk but the caller context ended, it returns
// the validated response with the context error and leaves the first-request
// path and salt state unchanged.
func (fw *FileWrite) Finish(ctx context.Context, offset int64, data []byte, sizeBytes int64, mode uint32) (*ownsandv1.WriteFileResponse, error) {
	if mode == 0 {
		mode = 0o644
	}
	return fw.send(ctx, offset, data, &ownsandv1.WriteFileFinish{SizeBytes: sizeBytes, Mode: mode})
}

func (fw *FileWrite) send(ctx context.Context, offset int64, data []byte, finish *ownsandv1.WriteFileFinish) (*ownsandv1.WriteFileResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case fw.busy <- struct{}{}:
	}
	defer func() { <-fw.busy }()
	// Cancellation can race with the previous call releasing its turn.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := fw.s
	req := &ownsandv1.WriteFileRequest{OrganizationId: s.org, SandboxId: s.id, WriteId: fw.op.id, Offset: offset, Data: data, Finish: finish}
	if fw.first {
		req.Path, req.BindingSalt = fw.path, fw.salt
	}
	if err := validate.WriteFileRequest(req, fw.first); err != nil {
		return nil, err
	}
	res, err := fw.op.send(ctx, req)
	if err != nil {
		// op.send returns the response when a valid acknowledgement arrived
		// and the caller context then ended. Validate it without advancing the
		// write state so a relaying caller can account for the acknowledged
		// bytes; a rejected acknowledgement still returns no response.
		if res != nil && fw.validateAck(res, req, offset, data, finish) == nil {
			return res, err
		}
		return nil, err
	}
	if err := fw.validateAck(res, req, offset, data, finish); err != nil {
		return nil, err
	}
	// Only a validated acknowledgement proves the guest has the path and the
	// salt; a rejected first reply keeps them for an explicit retry.
	fw.first = false
	return res, nil
}

func (fw *FileWrite) validateAck(res *ownsandv1.WriteFileResponse, req *ownsandv1.WriteFileRequest, offset int64, data []byte, finish *ownsandv1.WriteFileFinish) error {
	if res.GetWriteId() != req.GetWriteId() {
		return fw.op.dpErr(connect.NewError(connect.CodeInternal, errors.New("ownsand: write result ID does not match the request write ID")))
	}
	if res.GetOffset() != offset || res.GetLength() != int64(len(data)) {
		return fw.op.dpErr(fmt.Errorf("ownsand: write result for offset %d length %d, sent offset %d length %d", res.GetOffset(), res.GetLength(), offset, len(data)))
	}
	if finish != nil {
		return fw.op.checkFinish(res, finish.GetSizeBytes())
	}
	return fw.op.checkNotFinished(res)
}

// readChunk fills buf from r. It returns io.EOF, also together with n > 0,
// only when r reports a clean end of input, and returns every other error from
// r unchanged. Unlike io.ReadFull, it never turns a short read into
// io.ErrUnexpectedEOF, so a source that reports io.ErrUnexpectedEOF (for
// example a truncated compressed stream) is not mistaken for the end of input.
//
// Before each call to r.Read it checks the caller's context, then the handle
// for peer-capable transports. If either check fails, the caller discards
// the buffered bytes because the agent has yet to acknowledge them.
func (s *Sandbox) readChunk(ctx context.Context, r io.Reader, buf []byte) (int, error) {
	const maxEmptyReads = 100
	n, empty := 0, 0
	for n < len(buf) {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if s.c.transport != TransportRelay {
			select {
			case <-s.dp.done:
				return n, closedHandleError(ctx)
			default:
			}
		}
		m, err := r.Read(buf[n:])
		n += m
		if err != nil {
			return n, err
		}
		if m > 0 {
			empty = 0
		} else if empty++; empty >= maxEmptyReads {
			// Guard against a reader that makes no progress without an error.
			return n, io.ErrNoProgress
		}
	}
	return n, nil
}

// WriteFileBytes writes data to the guest file at path.
func (s *Sandbox) WriteFileBytes(ctx context.Context, path string, data []byte, opts WriteOptions) error {
	_, err := s.WriteFile(ctx, path, bytes.NewReader(data), opts)
	return err
}

type writeOp struct {
	s     *Sandbox
	id    string
	grant *relayGrant
}

func (op *writeOp) checkFinish(res *ownsandv1.WriteFileResponse, sizeBytes int64) error {
	if !res.GetFinished() {
		return op.dpErr(errors.New("ownsand: the last chunk was acknowledged without finish"))
	}
	if res.GetSizeBytes() != sizeBytes {
		return op.dpErr(fmt.Errorf("ownsand: the agent reported a final size of %d bytes, requested %d", res.GetSizeBytes(), sizeBytes))
	}
	return nil
}

// checkNotFinished rejects an acknowledgement that reports the file as
// finished for a request without finish. Only the last request can complete
// and rename the file, so such a reply contradicts the request.
func (op *writeOp) checkNotFinished(res *ownsandv1.WriteFileResponse) error {
	if res.GetFinished() {
		return op.dpErr(errors.New("ownsand: a chunk without finish was acknowledged as finished"))
	}
	return nil
}

func (op *writeOp) dpErr(err error) error {
	return dataPathOperationError("write-file", op.id, false, err)
}

// send delivers one chunk or finish request until the agent acknowledges
// it. One 60-second recovery budget applies to the unacknowledged request;
// only an acknowledgement resets it.
func (op *writeOp) send(ctx context.Context, req *ownsandv1.WriteFileRequest) (*ownsandv1.WriteFileResponse, error) {
	s := op.s
	t := s.c.timing
	rec := newRecovery(t.recoveryWindow)
	sessionErrors := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sess, err := s.dp.route(ctx)
		if err != nil {
			return nil, op.dpErr(err)
		}
		var res *ownsandv1.WriteFileResponse
		authErr := false
		if sess != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, cerr
			}
			// Routing may use the rest of the recovery window. Check before
			// starting the write, which has its own independent deadline.
			if rec.expired() {
				return nil, op.dpErr(rec.deadlineErr())
			}
			res, err = op.p2pAttempt(ctx, sess, req)
		} else {
			res, authErr, err = op.relayAttempt(ctx, req, rec)
		}
		if err == nil {
			// The caller's context stays authoritative: an acknowledgement that
			// arrives after the caller canceled or timed out is not accepted,
			// so no progress or offset advances for it. contextEnded also
			// rejects a reply handled at or after the caller's deadline while
			// the timer has yet to publish the context error. The guest may
			// already have applied the chunk; a later call with the same write
			// ID replays it, which keeps the remote effect idempotent.
			// Return the response with the error so FileWrite can validate it
			// and report the acknowledged chunk to its caller for accounting.
			if cerr := contextEnded(ctx); cerr != nil {
				return res, cerr
			}
			if res.GetWriteId() != req.GetWriteId() {
				return nil, op.dpErr(connect.NewError(connect.CodeInternal, errors.New("ownsand: write result ID does not match the request write ID")))
			}
			return res, nil
		}
		if res != nil {
			// A peer attempt returns the validated acknowledgement together
			// with the caller's context error when the receive path preserved
			// a result frame after the caller's context ended. Keep the
			// response so FileWrite can validate it and report the
			// acknowledged chunk for accounting, as the relay path does.
			return res, err
		}
		if err == errHandleClosed {
			// As in readOp.run: callerDeadlineEnded below would replace the
			// error with a near caller deadline. A context that ended keeps
			// priority.
			return nil, closedHandleError(ctx)
		}
		if sess != nil && s.dp.handleSessionError(sess, err) {
			if cerr := ctx.Err(); cerr != nil {
				return nil, cerr
			}
			if isRoutineSessionEnd(err) && rec.expired() {
				return nil, op.dpErr(rec.deadlineErr())
			}
			sessionErrors++
			if sessionErrors > 5 {
				return nil, op.dpErr(err)
			}
			continue
		}
		// The caller's context stays authoritative. It can end while the
		// attempt fails, so the attempt can report a status that the server
		// answered for the caller's deadline (Connect sends the deadline as a
		// timeout header, and the server's timer can fire first) or the
		// stream reset of the cancellation. classify would take such an
		// error for a terminal failure of the operation.
		if cerr := callerDeadlineEnded(ctx, err, t.callerDeadlineSkew, nil); cerr != nil {
			return nil, cerr
		}
		if authErr {
			return nil, op.dpErr(err)
		}
		kind, delay := classify(ctx, err)
		if kind == failTerminal {
			return nil, op.dpErr(err)
		}
		rec.fail(err)
		if sess == nil && kind != failExhausted {
			op.grant.discard()
		}
		if berr := rec.backoff(ctx, t, delay); berr != nil {
			return nil, op.dpErr(berr)
		}
		// The caller's context has precedence over the end of the window.
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		if rec.expired() {
			// The back-off woke after the window ended. The raw last failure
			// can wrap context.DeadlineExceeded, which dpErr would take for
			// a cancellation by the caller.
			return nil, op.dpErr(rec.deadlineErr())
		}
	}
}

func (op *writeOp) p2pAttempt(ctx context.Context, sess *p2pSession, req *ownsandv1.WriteFileRequest) (*ownsandv1.WriteFileResponse, error) {
	// Record the attempt deadline on the monotonic clock before the attempt
	// context starts its timer, as relayAttempt does. The cancellation cause
	// is set by a timer callback that can still be pending when the SDK
	// handles the result frame at or after the deadline, so the
	// acknowledgement is also compared with this deadline.
	attemptDeadline := time.Now().Add(op.s.c.timing.writeAttemptDeadline)
	actx, cancel := op.s.c.timing.writeAttemptContext(ctx)
	defer cancel()
	attemptErr := func(err error) error {
		if callerErr := contextEnded(ctx); callerErr != nil {
			return callerErr
		}
		if context.Cause(actx) == errAttemptDeadline {
			return errAttemptDeadline
		}
		return err
	}

	st, err := sess.openStream(actx, proto.Clone(req))
	if err != nil {
		return nil, attemptErr(err)
	}
	defer st.close()
	for {
		f, err := st.recvWriteResult(actx, op.s.dp.done)
		if err != nil {
			return nil, attemptErr(err)
		}
		switch f.GetKind() {
		case ownsandv1.DataFrameKind_DATA_FRAME_KIND_FILE_WRITE_RESULT:
			// The caller's context stays authoritative: the receive path
			// preserves a queued result frame after the caller's context
			// ended, so report the caller's error with the validated
			// acknowledgement instead of accepting it. send keeps the
			// response for accounting while the write reports the caller's
			// error.
			if callerErr := contextEnded(ctx); callerErr != nil {
				return f.GetFileWriteResult(), callerErr
			}
			// An acknowledgement handled at or after the attempt deadline is
			// late: report the attempt deadline so send resends the identical
			// request, which the agent answers from its recorded write.
			if errors.Is(context.Cause(actx), errAttemptDeadline) || !time.Now().Before(attemptDeadline) {
				return nil, errAttemptDeadline
			}
			return f.GetFileWriteResult(), nil
		case ownsandv1.DataFrameKind_DATA_FRAME_KIND_ERROR:
			return nil, errorFromDetail(f.GetError())
		}
	}
}

func (op *writeOp) relayAttempt(ctx context.Context, req *ownsandv1.WriteFileRequest, rec *recovery) (*ownsandv1.WriteFileResponse, bool, error) {
	c := op.s.c
	t := c.timing
	op.s.dp.setInUse(ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY)
	if err := op.grant.ensure(ctx, t.writeCallLimit+t.streamMargin, rec); err != nil {
		return nil, true, err
	}
	if _, expired := rec.streamCutoff(); expired {
		// The recovery window ended while the grant was renewed: start no
		// retry. The initial attempt has no active window, so it never takes
		// this path, and a retry that starts in time may still finish after
		// the window. Return the error as an authorization-class (terminal)
		// result so that send does not classify, back off or retry it.
		return nil, true, rec.deadlineErr()
	}
	defer op.grant.streamEnded()
	// Record the attempt deadline on the monotonic clock before the attempt
	// context starts its timer, so the deadline is never later than the
	// timer's. The cancellation cause is set by a timer callback that can
	// still be pending when the SDK handles a reply at or after the
	// deadline, so the acknowledgement is also compared with this deadline.
	attemptDeadline := time.Now().Add(t.writeAttemptDeadline)
	actx, cancel := t.writeAttemptContext(ctx)
	defer cancel()
	res, err := c.relayFor(op.grant).WriteFile(actx, relayRequest(op.grant, proto.Clone(req).(*ownsandv1.WriteFileRequest)))
	if err != nil {
		if errors.Is(context.Cause(actx), errAttemptDeadline) && contextEnded(ctx) == nil {
			return nil, false, errAttemptDeadline
		}
		return nil, false, err
	}
	// A transport can finish the call after the attempt deadline passed (the
	// response was already in flight when the deadline fired). Such a late
	// acknowledgement must not confirm the chunk: report the attempt
	// deadline so send retries the identical request, which the agent
	// answers from its recorded write. A reply handled at the deadline or
	// later is late even when the timer callback has not set the cause yet.
	// The caller's context stays authoritative: send returns its error, and
	// an earlier caller deadline is never reported as the attempt deadline.
	if contextEnded(ctx) == nil && (errors.Is(context.Cause(actx), errAttemptDeadline) || !time.Now().Before(attemptDeadline)) {
		return nil, false, errAttemptDeadline
	}
	return res.Msg, false, nil
}
