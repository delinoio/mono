// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// ChunkSize is the largest chunk of WriteDevSessionFile and
// ReadDevSessionFile: 1 MiB.
const ChunkSize = 1 << 20

// TransferPhase is the phase of a sync or download.
type TransferPhase int

const (
	// TransferPreparing: reading the dev session, listing and hashing local
	// files, reading the manifest, or packing the guest directory.
	TransferPreparing TransferPhase = iota + 1
	// TransferUploading: sending the archive.
	TransferUploading
	// TransferDownloading: receiving the file or archive.
	TransferDownloading
	// TransferApplying: extracting, deleting and writing the manifest in
	// the guest, or extracting and moving the download locally.
	TransferApplying
	// TransferDone: the transfer ended successfully.
	TransferDone
)

// String returns the stable identifier of p.
func (p TransferPhase) String() string {
	switch p {
	case TransferPreparing:
		return "preparing"
	case TransferUploading:
		return "uploading"
	case TransferDownloading:
		return "downloading"
	case TransferApplying:
		return "applying"
	case TransferDone:
		return "done"
	}
	return fmt.Sprintf("TransferPhase(%d)", int(p))
}

// TransferProgress reports the progress of a sync or download.
type TransferProgress struct {
	Phase TransferPhase
	// BytesDone and BytesTotal count the bytes of the archive or file on
	// the wire. BytesTotal is zero until it is known.
	BytesDone  int64
	BytesTotal int64
}

// writeGuestFile uploads r to the guest path with WriteDevSessionFile in
// chunks of at most 1 MiB that share one write_id; the last chunk has final
// set. An empty r writes an empty file. Transient RPC failures are retried
// with the same chunk request. progress receives the bytes confirmed by
// valid write acknowledgements.
func (c *Client) writeGuestFile(ctx context.Context, s *sandrunv1.DevSession, path string, mode uint32, r io.Reader, progress func(int64)) (int64, error) {
	n, _, err := c.uploadGuestFile(ctx, s, path, mode, r, progress)
	return n, err
}

// writeGuestRecord writes the manifest or a recovery journal. For a failed
// write, finalSent reports whether the SDK sent a request for the final chunk.
// The guest cannot publish a write whose final chunk it never received, so
// only a failure with finalSent can have an unknown outcome.
func (c *Client) writeGuestRecord(ctx context.Context, s *sandrunv1.DevSession, path string, body []byte) (finalSent bool, err error) {
	_, finalSent, err = c.uploadGuestFile(ctx, s, path, 0o644, bytes.NewReader(body), nil)
	return finalSent, err
}

// uploadGuestFile implements writeGuestFile. finalSent reports whether the
// SDK sent at least one request for the final chunk.
func (c *Client) uploadGuestFile(ctx context.Context, s *sandrunv1.DevSession, path string, mode uint32, r io.Reader, progress func(int64)) (written int64, finalSent bool, err error) {
	cur := make([]byte, ChunkSize)
	nxt := make([]byte, ChunkSize)
	n, eof, err := readUploadChunk(r, cur)
	if err != nil {
		return 0, false, err
	}
	cur = cur[:n]
	var writeID string
	var offset int64
	for {
		final := eof
		var m int
		if !final {
			m, eof, err = readUploadChunk(r, nxt)
			if err != nil {
				return offset, false, err
			}
			final = m == 0
		}
		if writeID == "" {
			// Start the OwnSand admission window after the first chunk and its
			// lookahead are ready, so slow source reads cannot consume it.
			writeID, err = uuidv7.NewString()
			if err != nil {
				return 0, false, err
			}
		}
		req := &sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: s.GetOrganizationId(),
			DevSessionId:   s.GetDevSessionId(),
			WriteId:        writeID,
			Path:           path,
			Offset:         offset,
			Data:           cur,
			Final:          final,
		}
		if final {
			req.Mode = mode
		}
		if sent, err := c.writeGuestChunk(ctx, req); err != nil {
			return offset, final && sent, err
		}
		offset += int64(len(cur))
		if progress != nil {
			progress(offset)
		}
		if final {
			return offset, true, nil
		}
		cur, nxt = nxt[:m], cur[:cap(cur)]
	}
}

// readUploadChunk fills buf or stops at the first reader error. A clean EOF
// marks the end of input. Other errors are returned even if the read fills buf.
func readUploadChunk(r io.Reader, buf []byte) (int, bool, error) {
	n := 0
	for n < len(buf) {
		m, err := r.Read(buf[n:])
		n += m
		if err == io.EOF {
			return n, true, nil
		}
		if err != nil {
			return n, false, err
		}
	}
	return n, false, nil
}

type readLimitError struct {
	observed int64
}

func (e *readLimitError) Error() string {
	return fmt.Sprintf("guest file read exceeds the size limit at %d bytes", e.observed)
}

// readGuestFile streams the guest file at path into w with
// ReadDevSessionFile and returns its size. It stops with an error when the
// file is larger than limit bytes. After a transient failure or a stream
// that ends without its end message, it continues from the last offset with
// the same read_id, because the guest serves every call of a read_id from
// one snapshot of the file: a new read_id would join the start of one
// version of the file to the rest of a later version. progress receives the
// bytes received so far. A chunk whose local write fails while the transfer
// is live counts as received; a chunk that exceeds limit does not.
func (c *Client) readGuestFile(ctx context.Context, s *sandrunv1.DevSession, path string, limit int64, w io.Writer, progress func(int64)) (int64, error) {
	var offset int64
	bo := backoff{min: c.timing.backoffMin, max: c.timing.backoffMax}
	readID, err := uuidv7.NewString()
	if err != nil {
		return 0, err
	}
	idle := newTransferWindow(ctx, c.timing.retryBudget)
	defer idle.close()

	for attempt := 0; ; attempt++ {
		if err := idle.check(false); err != nil {
			return offset, err
		}
		stream, err := c.devSessions.ReadDevSessionFile(idle.ctx, connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: s.GetOrganizationId(),
			DevSessionId:   s.GetDevSessionId(),
			ReadId:         readID,
			Path:           path,
			Offset:         offset,
		}))
		if err == nil {
			for stream.Receive() {
				if err := idle.check(false); err != nil {
					_ = stream.Close()
					return offset, err
				}
				msg := stream.Msg()
				if end := msg.GetEnd(); end != nil {
					_ = stream.Close()
					if end.GetSizeBytes() != offset {
						return offset, errorf("read of the guest file ended at byte %d of %d", offset, end.GetSizeBytes())
					}
					return offset, nil
				}
				ch := msg.GetChunk()
				if ch == nil {
					continue
				}
				if ch.GetOffset() != offset {
					_ = stream.Close()
					return offset, errorf("read of the guest file returned offset %d, want %d", ch.GetOffset(), offset)
				}
				data := ch.GetData()
				if len(data) == 0 {
					continue
				}
				observed := offset + int64(len(data))
				if observed > limit {
					_ = stream.Close()
					return offset, &readLimitError{observed: observed}
				}
				n, err := w.Write(data)
				if err == nil && n != len(data) {
					err = io.ErrShortWrite
				}
				if err != nil {
					_ = stream.Close()
					// A writer that blocked past the end of the caller context
					// or the transfer window often fails with an unrelated I/O
					// error; report the context error in that case.
					if ctxErr := idle.check(false); ctxErr != nil {
						return offset, ctxErr
					}
					// The chunk passed validation and the read limit, and the
					// transfer is live, so the SDK received it even though the
					// local write failed. Count it in the progress, as
					// TransferProgress documents, but leave the returned offset
					// at the last byte that the writer confirmed.
					if progress != nil {
						progress(offset + int64(len(data)))
					}
					return offset, err
				}
				offset += int64(n)
				if err := idle.check(true); err != nil {
					_ = stream.Close()
					return offset, err
				}
				bo.reset()
				if progress != nil {
					progress(offset)
				}
			}
			err = stream.Err()
			_ = stream.Close()
			if err == nil {
				err = errors.New("the read stream ended without its end message")
			}
		}
		retry := transient(ctx, err)
		if ctxErr := idle.check(false); ctxErr != nil {
			return offset, ctxErr
		}
		if !retry {
			return offset, err
		}
		delay := bo.next()
		c.logger.DebugContext(ctx, "SandRun read file retries", "read_id", readID, "attempt", attempt+1, "delay", delay, "code", codeText(err))
		if err := sleep(idle.ctx, delay); err != nil {
			return offset, transferContextError(idle.ctx)
		}
	}
}

var errTransferBudget = fmt.Errorf("sandrun: file transfer retry budget expired: %w", context.DeadlineExceeded)

func transferContextError(ctx context.Context) error {
	if context.Cause(ctx) == errTransferBudget {
		return localError(connect.CodeDeadlineExceeded, errTransferBudget)
	}
	return ctx.Err()
}

// transferContext keeps deadlines local while forwarding cancellation and values.
type transferContext struct{ context.Context }

func (transferContext) Deadline() (time.Time, bool) { return time.Time{}, false }

// transferWindow covers RPCs and backoff for a write chunk or a read.
type transferWindow struct {
	caller context.Context
	ctx    context.Context
	cancel context.CancelCauseFunc
	budget time.Duration
	timer  *time.Timer

	mu       sync.Mutex
	deadline time.Time
}

func newTransferWindow(ctx context.Context, budget time.Duration) *transferWindow {
	// Connect rounds transmitted deadlines down to milliseconds. Keep the
	// caller deadline local too, so the server cannot expire it first.
	callCtx, cancel := context.WithCancelCause(transferContext{ctx})
	w := &transferWindow{
		caller:   ctx,
		ctx:      callCtx,
		cancel:   cancel,
		budget:   budget,
		deadline: time.Now().Add(budget),
	}
	w.timer = time.AfterFunc(time.Until(w.deadline), func() { _ = w.check(false) })
	return w
}

func (w *transferWindow) close() {
	w.timer.Stop()
	w.cancel(nil)
}

// check serializes expiry with progress. A callback from before a timer
// reset may still run, so it checks the current deadline under the lock.
func (w *transferWindow) check(progress bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := transferContextError(w.ctx); err != nil {
		return err
	}
	if err := w.caller.Err(); err != nil {
		return err
	}
	now := time.Now()
	if callerDeadline, ok := w.caller.Deadline(); ok && !now.Before(callerDeadline) && !callerDeadline.After(w.deadline) {
		return context.DeadlineExceeded
	}
	if !now.Before(w.deadline) {
		w.cancel(errTransferBudget)
		return transferContextError(w.ctx)
	}
	if progress {
		w.deadline = now.Add(w.budget)
		w.timer.Reset(time.Until(w.deadline))
	}
	return nil
}

// unconfirmedWriteError marks a failed write of a final chunk that the guest
// may still publish after the call returned. It keeps the message, the chain
// and the Connect code of the error it wraps, so callers see the same error;
// only finalWriteOutcomeUnknown reads the marker.
type unconfirmedWriteError struct{ err error }

func (e *unconfirmedWriteError) Error() string { return e.err.Error() }
func (e *unconfirmedWriteError) Unwrap() error { return e.err }

// markUnconfirmedWrite wraps err with unconfirmedWriteError when the guest may
// still publish the write that failed with err. It returns other errors, such
// as a local size rejection that happens before any request, unchanged.
func markUnconfirmedWrite(ctx context.Context, err error) error {
	if err == nil || !finalWriteOutcomeUnknown(ctx, err) {
		return err
	}
	var marked *unconfirmedWriteError
	if errors.As(err, &marked) {
		return err
	}
	return &unconfirmedWriteError{err: err}
}

// writeGuestChunk shares one deadline across the chunk's attempts and backoff.
//
// A retried attempt of a final chunk can be admitted by the guest even though
// its response was lost, and the admitted write can publish after a later
// attempt failed with a definitive rejection. The returned error then says
// only that the last attempt was rejected, so the function marks it with
// unconfirmedWriteError, and a matching acknowledgement from a later attempt
// settles the write and returns nil.
//
// sent reports whether the SDK sent at least one request for the chunk. It is
// false when the caller or the transfer window ended before the first attempt.
func (c *Client) writeGuestChunk(ctx context.Context, req *sandrunv1.WriteDevSessionFileRequest) (sent bool, err error) {
	window := newTransferWindow(ctx, c.timing.retryBudget)
	defer window.close()
	bo := backoff{min: c.timing.backoffMin, max: c.timing.backoffMax}
	earlierUnknown := false
	for attempt := 0; ; attempt++ {
		if err := window.check(false); err != nil {
			return sent, err
		}
		sent = true
		reply, err := c.devSessions.WriteDevSessionFile(window.ctx, connect.NewRequest(req))
		retry := transient(ctx, err)
		if ctxErr := window.check(false); ctxErr != nil {
			return sent, ctxErr
		}
		if err == nil {
			return sent, checkWriteAcknowledgement(req, reply)
		}
		if !retry {
			// Only this rejection can look definitive. The other returns are
			// context and acknowledgement errors that finalWriteOutcomeUnknown
			// already treats as unknown, and callers compare context errors
			// by identity.
			if earlierUnknown && req.GetFinal() {
				return sent, &unconfirmedWriteError{err: err}
			}
			return sent, err
		}
		if finalWriteOutcomeUnknown(ctx, err) {
			earlierUnknown = true
		}
		delay := bo.next()
		c.logger.DebugContext(ctx, "sandrun rpc retries", "op", "write-file", "id", req.GetWriteId(), "attempt", attempt+1, "delay", delay, "code", codeText(err))
		if err := sleep(window.ctx, delay); err != nil {
			return sent, transferContextError(window.ctx)
		}
	}
}

func checkWriteAcknowledgement(req *sandrunv1.WriteDevSessionFileRequest, reply *connect.Response[sandrunv1.WriteDevSessionFileResponse]) error {
	if reply == nil || reply.Msg == nil {
		return localError(connect.CodeDataLoss, errorf("missing guest file write acknowledgement"))
	}
	ack := reply.Msg
	length := int64(len(req.GetData()))
	var field string
	switch {
	case ack.GetWriteId() != req.GetWriteId():
		field = "write_id"
	case ack.GetOffset() != req.GetOffset():
		field = "offset"
	case ack.GetLength() != length:
		field = "length"
	case ack.GetFinished() != req.GetFinal():
		field = "finished"
	case req.GetFinal() && ack.GetSizeBytes() != req.GetOffset()+length:
		field = "size_bytes"
	default:
		return nil
	}
	return localError(connect.CodeDataLoss, errorf("guest file write acknowledgement mismatch for %s", field))
}

// runningSession reads the dev session and checks that it is RUNNING and
// has a workspace path whose sibling file names fit the guest filesystem.
func (c *Client) runningSession(ctx context.Context, org, id string) (*sandrunv1.DevSession, error) {
	res, err := c.devSessions.GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: id}))
	if err != nil {
		return nil, err
	}
	s := res.Msg.GetDevSession()
	if s.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: the dev session is %s, not running", enumText(s.GetState())))
	}
	if s.GetWorkspacePath() == "" {
		return nil, localError(connect.CodeFailedPrecondition, errNoWorkspace)
	}
	if err := checkWorkspaceSiblingNames(s); err != nil {
		return nil, err
	}
	if s.GetOrganizationId() == "" {
		s.OrganizationId = org
	}
	if s.GetDevSessionId() == "" {
		s.DevSessionId = id
	}
	return s, nil
}
