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
	// Close releases W. run calls it after its last log record, when it
	// returns; nil when W needs no release. Without it the log file handle
	// outlives run, which blocks the removal of the file on Windows (tests
	// that run the helper in process).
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

// terminateLogTail ends an unfinished last record of f with a newline, so
// that the first record that the helper appends starts on its own line. An
// earlier run can leave a record without its newline when it stops in the
// middle of a write. An empty file and a file that ends with a newline stay
// unchanged, and the old bytes are never altered.
func terminateLogTail(f *os.File) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() == 0 {
		return nil
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], st.Size()-1); err != nil {
		return err
	}
	if last[0] == '\n' {
		return nil
	}
	_, err = f.Write([]byte{'\n'})
	return err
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
	if err := terminateLogTail(f); err != nil {
		_ = f.Close()
		return logOutput{}, &logSetupError{operation: openGuestLog, cause: err}
	}
	out.W = f
	out.Close = f.Close
	return out, nil
}
