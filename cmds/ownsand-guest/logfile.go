// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
)

// Log file of the Windows service in the state directory. A service has no
// standard error, so the service logs to this file; at start a file larger
// than logRotateBytes moves to logFile + ".1". The file logic lives here, and
// not in service_windows.go, so that it builds and runs in tests on every
// platform; only the Windows service uses it outside tests.
const (
	logFile        = "guest.log"
	logRotateBytes = 16 << 20
)

// logOutput is what an opener of the helper log returns: the writer for the
// log, and diagnostics of the setup that the opener could not log itself,
// because the logger does not exist before the opener returns.
type logOutput struct {
	W io.Writer
	// Notes write local startup warnings before runtime logging starts.
	Notes []func(*slog.Logger)
	// Close releases W. runWithHooks calls it after its last log record, when
	// it returns; nil when W needs no release. Without it the log file handle
	// outlives runWithHooks, which blocks the removal of the file on Windows
	// (tests that run the helper in process).
	Close func() error
}

// rotateLog moves the file at path to path + ".1" when it is larger than
// limit bytes, replacing an earlier archive. A missing file and a file of at
// most limit bytes need no rotation. The error of a failed move is
// returned, with the file and the earlier archive unchanged.
func rotateLog(path string, limit int64) error {
	st, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if st.Size() <= limit {
		return nil
	}
	return os.Rename(path, path+".1")
}

// hasUnterminatedTail reports whether f is nonempty and its last byte is not
// a newline: an earlier run stopped in the middle of a record.
func hasUnterminatedTail(f *os.File) (bool, error) {
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	if st.Size() == 0 {
		return false, nil
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], st.Size()-1); err != nil {
		return false, err
	}
	return last[0] != '\n', nil
}

// tailTerminatingWriter ends an unfinished last record with a newline in the
// same write as the next record that it appends, so that the record starts
// on its own line. The unfinished record is either the tail that the file
// had at open or a prefix that a failed write committed later. The open
// itself leaves the file unchanged: a start that writes nothing keeps the
// file byte for byte, and a rotation of that file later archives the old
// bytes only. An empty file and a file that ends with a newline get no
// separator. Calls must not run concurrently; the slog handler that writes
// here serializes them.
type tailTerminatingWriter struct {
	w io.Writer
	// pending reports that the last committed byte is not a newline.
	pending bool
}

// Write returns the number of bytes of p that were written, without the
// separator, and the error of the underlying writer.
func (t *tailTerminatingWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return t.w.Write(p)
	}
	buf, separator := p, 0
	if t.pending {
		buf = make([]byte, 0, len(p)+1)
		buf = append(append(buf, '\n'), p...)
		separator = 1
	}
	n, err := t.w.Write(buf)
	if n > 0 {
		t.pending = buf[n-1] != '\n'
	}
	return max(n-separator, 0), err
}

type logSetupOperation string

const (
	createLogStateDir logSetupOperation = "could not create the service state directory"
	openGuestLog      logSetupOperation = "could not open " + logFile
)

type logSetupError struct {
	operation logSetupOperation
	cause     error
}

func (e *logSetupError) Error() string { return string(e.operation) + ": " + e.cause.Error() }
func (e *logSetupError) Unwrap() error { return e.cause }

// openLogFile opens the log file of the state directory for appending and
// rotates it first when it is larger than limit bytes. A failed rotation
// does not stop the helper: the log keeps growing in the active file until a
// later start rotates it, and the failure is returned as a note that logs
// one warning once the logger exists. A file that cannot be opened is an
// error.
func openLogFile(stateDir string, limit int64) (logOutput, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return logOutput{}, &logSetupError{operation: createLogStateDir, cause: err}
	}
	path := filepath.Join(stateDir, logFile)
	var out logOutput
	if err := rotateLog(path, limit); err != nil {
		out.Notes = append(out.Notes, func(logger *slog.Logger) {
			logger.Warn("log rotation failed; appending to the active log",
				"operation", "rotate", "path", path, "archive", path+".1", "limit_bytes", limit, "error", err)
		})
	}
	// The file opens for reading too, to inspect its last byte.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return logOutput{}, &logSetupError{operation: openGuestLog, cause: err}
	}
	unterminated, err := hasUnterminatedTail(f)
	if err != nil {
		_ = f.Close()
		return logOutput{}, &logSetupError{operation: openGuestLog, cause: err}
	}
	out.W = &tailTerminatingWriter{w: f, pending: unterminated}
	out.Close = f.Close
	return out, nil
}
