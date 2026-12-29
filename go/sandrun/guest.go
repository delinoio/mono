// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const (
	// cleanupTimeout bounds guest cleanup for sync and directory downloads.
	cleanupTimeout = 30 * time.Second
	// guestExecRecoveryWait bounds the wait for a terminal result after a
	// guest command loses its exec stream.
	guestExecRecoveryWait = 30 * time.Second
)

// guestOp names one guest command.
type guestOp int

const (
	opLock guestOp = iota + 1
	opApply
	opCleanup
	opProbe
	opRemoveArchive
	opInspect
)

func (op guestOp) String() string {
	switch op {
	case opLock:
		return "lock"
	case opApply:
		return "apply"
	case opCleanup:
		return "cleanup"
	case opProbe:
		return "probe"
	case opRemoveArchive:
		return "remove-archive"
	case opInspect:
		return "inspect"
	}
	return fmt.Sprintf("guestOp(%d)", int(op))
}

// guestCommand returns the argument array of a guest command for os.
func guestCommand(os sandrunv1.GuestOs, op guestOp) ([]string, error) {
	switch os {
	case sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS:
		return []string{"sh", "-c", posixScripts[op], "sandrun"}, nil
	case sandrunv1.GuestOs_GUEST_OS_WINDOWS:
		return []string{
			"powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive",
			"-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShell(stripScriptComments(windowsScripts[op])),
		}, nil
	}
	return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: unsupported guest OS %s", os))
}

// stripScriptComments drops the lines of a PowerShell script that hold only a
// comment: "#" in PowerShell and "//" in the C# of its here-strings. The
// comments stay next to their code without counting against the Windows
// command line limit. No script has a string with a line of this shape.
func stripScriptComments(script string) string {
	var b strings.Builder
	for line := range strings.Lines(script) {
		if t := strings.TrimSpace(line); !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "//") {
			b.WriteString(line)
		}
	}
	return b.String()
}

// encodePowerShell returns the -EncodedCommand form of script: base64 of
// its UTF-16LE encoding.
func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 0, len(u)*2)
	for _, r := range u {
		b = append(b, byte(r), byte(r>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// guestResult is the captured result of a guest command.
type guestResult struct {
	exitCode int64
	// stdout holds the initial chunks through the one that reaches guestOutputLimit.
	stdout []byte
	// stderr holds up to the last guestOutputLimit bytes.
	stderr []byte
	// stderrDropped is true when the capture limit discarded stderr bytes
	// that contain non-whitespace (diagnostic) text.
	stderrDropped bool
	// stderrCarry holds the leading bytes of a UTF-8 character that the
	// capture limit cut from the head of stderr and that no later discard
	// classified. The head of stderr holds the rest of that character.
	stderrCarry []byte
	// linkFailures lists the paths of all linkFailedPrefix lines of
	// stdout, also those after the captured start of stdout.
	linkFailures []string
	// skippedPaths lists the paths of all deleteSkippedPrefix lines of
	// stdout: the removals that the apply command did not run.
	skippedPaths []string
	// outputLost is true when linkFailures and skippedPaths can be
	// incomplete: the exec lost output, or a stdout line was longer than
	// guestOutputLimit.
	outputLost bool
	// pruneDone is true when stdout holds pruneDoneLine: the apply command
	// finished its prune steps. It is false when the command failed before
	// or during them, and when the exec lost the line (see outputLost).
	pruneDone bool
}

// guestOutputLimit sets the stdout capture threshold, the stderr capture
// limit and the maximum line length for the link failure scan.
const guestOutputLimit = 64 << 10

// guestStderrCapture keeps the latest guestOutputLimit bytes of stderr in
// stream order and records whether it discarded diagnostic text.
type guestStderrCapture struct {
	tail []byte
	// discardedText is true when a discarded byte range contained
	// non-whitespace text. Whitespace-only discards do not set it.
	discardedText bool
	// carry holds the bytes of an incomplete trailing UTF-8 character from
	// the previous discard. A character can span several discards, so
	// noteDiscard classifies it only after the next discard completes it.
	// A carry that the stream never completes stays undecided.
	carry []byte
}

func (c *guestStderrCapture) append(chunk []byte) {
	if len(chunk) >= guestOutputLimit {
		c.noteDiscard(c.tail)
		c.noteDiscard(chunk[:len(chunk)-guestOutputLimit])
		c.tail = append(c.tail[:0], chunk[len(chunk)-guestOutputLimit:]...)
		return
	}
	if overflow := len(c.tail) + len(chunk) - guestOutputLimit; overflow > 0 {
		c.noteDiscard(c.tail[:overflow])
		copy(c.tail, c.tail[overflow:])
		c.tail = c.tail[:len(c.tail)-overflow]
	}
	c.tail = append(c.tail, chunk...)
}

// noteDiscard records whether dropped, the next bytes the capture discards
// in stream order, contain non-whitespace text. It classifies only complete
// UTF-8 characters, so a whitespace character split across discards does not
// count as text. Bytes that are not valid UTF-8 count as text.
func (c *guestStderrCapture) noteDiscard(dropped []byte) {
	if c.discardedText {
		return
	}
	if len(c.carry) > 0 {
		dropped = append(append(make([]byte, 0, len(c.carry)+len(dropped)), c.carry...), dropped...)
		c.carry = c.carry[:0]
	}
	// An incomplete character can only be the last utf8.UTFMax-1 bytes.
	for i := len(dropped) - 1; i >= max(len(dropped)-(utf8.UTFMax-1), 0); i-- {
		if !utf8.RuneStart(dropped[i]) {
			continue
		}
		if !utf8.FullRune(dropped[i:]) {
			c.carry = append(c.carry, dropped[i:]...)
			dropped = dropped[:i]
		}
		break
	}
	if len(bytes.TrimSpace(dropped)) > 0 {
		c.discardedText = true
		c.carry = nil
	}
}

// linkFailureScan finds the linkFailedPrefix, deleteSkippedPrefix and
// pruneDoneLine lines in a stdout stream that arrives in chunks.
type linkFailureScan struct {
	line  []byte
	long  bool // the current line is longer than guestOutputLimit
	lost  bool
	paths []string
	// sentLinks and sentRemovals limit retained marker paths to entries the
	// apply command received. A nil map keeps the scanner's standalone mode.
	sentLinks    map[string]string
	sentRemovals map[string]string
	seenLinks    map[string]struct{}
	seenRemovals map[string]struct{}
	// skipped holds the decoded paths of the deleteSkippedPrefix lines.
	skipped []string
	// pruneDone is true after a pruneDoneLine line.
	pruneDone bool
}

type guestScanPaths struct {
	links    []localFile
	removals []string
}

// expect records canonical paths sent to apply. Guest output is untrusted,
// and retaining these canonical values prevents a marker line's backing
// storage from being retained with the path.
func (s *linkFailureScan) expect(paths guestScanPaths) {
	s.sentLinks = make(map[string]string, len(paths.links))
	for _, link := range paths.links {
		rel := strings.ReplaceAll(link.rel, `\`, "/")
		s.sentLinks[rel] = rel
	}
	s.sentRemovals = make(map[string]string, len(paths.removals))
	for _, rel := range paths.removals {
		s.sentRemovals[rel] = rel
	}
}

func (s *linkFailureScan) write(b []byte) {
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		part := b
		if i >= 0 {
			part = b[:i]
		}
		if !s.long {
			if len(s.line)+len(part) > guestOutputLimit {
				s.long, s.lost, s.line = true, true, s.line[:0]
			} else {
				s.line = append(s.line, part...)
			}
		}
		if i < 0 {
			return
		}
		s.end()
		b = b[i+1:]
	}
}

// end ends the current line.
func (s *linkFailureScan) end() {
	if !s.long {
		line := bytes.TrimRight(s.line, "\r")
		if rel, ok := bytes.CutPrefix(line, []byte(linkFailedPrefix)); ok {
			path := string(rel)
			key := strings.ReplaceAll(path, `\`, "/")
			stored, sent := s.sentLinks[key]
			if s.sentLinks == nil {
				stored, sent = path, true
			}
			if sent {
				if s.seenLinks == nil {
					s.seenLinks = make(map[string]struct{})
				}
				if _, exists := s.seenLinks[key]; !exists {
					s.seenLinks[key] = struct{}{}
					s.paths = append(s.paths, stored)
				}
			}
		} else if bytes.HasPrefix(line, []byte(deleteSkippedPrefix)) {
			encoded := line[len(deleteSkippedPrefix):]
			decoded := make([]byte, hex.DecodedLen(len(encoded)))
			n, err := hex.Decode(decoded, encoded)
			if err == nil {
				path := string(decoded[:n])
				stored, sent := s.sentRemovals[path]
				if s.sentRemovals == nil {
					stored, sent = path, true
				}
				if sent {
					if s.seenRemovals == nil {
						s.seenRemovals = make(map[string]struct{})
					}
					if _, exists := s.seenRemovals[path]; !exists {
						s.seenRemovals[path] = struct{}{}
						s.skipped = append(s.skipped, stored)
					}
				}
			} else {
				s.lost = true
			}
		} else if bytes.Equal(line, []byte(pruneDoneLine)) {
			s.pruneDone = true
		}
	}
	s.line, s.long = s.line[:0], false
}

// guestRoot returns a working directory that is independent of the workspace.
func guestRoot(s *sandrunv1.DevSession) string {
	switch s.GetGuestOs() {
	case sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS:
		return "/"
	case sandrunv1.GuestOs_GUEST_OS_WINDOWS:
		p := s.GetWorkspacePath()
		if len(p) >= 3 && isASCIILetter(p[0]) && p[1:3] == `:\` {
			return p[:3]
		}
	}
	return ""
}

// runGuest runs one guest command through Exec and captures its output.
// It returns a result only when the command reports an explicit exit code.
func (c *Client) runGuest(ctx context.Context, s *sandrunv1.DevSession, op guestOp, env map[string]string, scanPaths guestScanPaths) (*guestResult, error) {
	cmd, err := guestCommand(s.GetGuestOs(), op)
	if err != nil {
		return nil, err
	}
	if s.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_MACOS {
		// Keep macOS tar from adding AppleDouble (._) files.
		env["COPYFILE_DISABLE"] = "1"
	}
	var out bytes.Buffer
	var stderr guestStderrCapture
	var scan linkFailureScan
	scan.expect(scanPaths)
	res, err := c.Exec(ctx, ExecParams{
		OrganizationID:   s.GetOrganizationId(),
		DevSessionID:     s.GetDevSessionId(),
		Command:          cmd,
		WorkingDirectory: guestRoot(s),
		Env:              env,
		OnEvent: func(ev ExecEvent) error {
			switch ev.Kind {
			case ExecEventStdout:
				if out.Len() < guestOutputLimit {
					out.Write(ev.Data)
				}
				scan.write(ev.Data)
			case ExecEventStderr:
				stderr.append(ev.Data)
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	c.logger.DebugContext(ctx, "SandRun guest command ended", "op", op.String(), "exec_id", res.ExecID, "result", res.Kind.String())
	switch res.Kind {
	case ExecResultFailed:
		return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: the guest %s command could not start (%s): %s", op, enumText(res.FailureReason), res.FailureMessage))
	case ExecResultSandboxEnded:
		return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: the dev session ended during the guest %s command (%s)", op, res.SandboxEndReason))
	}
	if res.Signal != nil {
		return nil, localError(connect.CodeInternal, fmt.Errorf("sandrun: the guest %s command ended with signal %d", op, *res.Signal))
	}
	if res.ExitCode == nil {
		return nil, localError(connect.CodeInternal, fmt.Errorf("sandrun: the guest %s command exited without an exit status", op))
	}
	scan.end()
	return &guestResult{
		exitCode:      *res.ExitCode,
		stdout:        out.Bytes(),
		stderr:        stderr.tail,
		stderrDropped: stderr.discardedText,
		stderrCarry:   stderr.carry,
		linkFailures:  scan.paths,
		skippedPaths:  scan.skipped,
		outputLost:    scan.lost || res.Incomplete,
		pruneDone:     scan.pruneDone,
	}, nil
}

func (c *Client) recoverGuestExec(ctx context.Context, s *sandrunv1.DevSession, streamErr *ExecStreamError) (*ExecResult, error) {
	waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), guestExecRecoveryWait)
	defer cancel()
	return c.AttachExec(waitCtx, AttachParams{
		OrganizationID: s.GetOrganizationId(),
		DevSessionID:   s.GetDevSessionId(),
		ExecID:         streamErr.ExecID,
		StdoutOffset:   streamErr.StdoutOffset,
		StderrOffset:   streamErr.StderrOffset,
	})
}

// failure returns the error of a guest command that exited with a nonzero
// code. The message carries the end of its standard error, which describes
// guest paths only, never file contents.
func (r *guestResult) failure(op guestOp) error {
	const excerptLimit = 2000
	stderr := r.stderr
	truncated := r.stderrDropped
	if len(stderr) == guestOutputLimit {
		// A full raw tail can start inside a UTF-8 character.
		for len(stderr) > 0 && !utf8.RuneStart(stderr[0]) {
			stderr = stderr[1:]
		}
		// The skipped bytes and the carry are the parts of that character.
		// They lose diagnostic text unless they form whitespace only.
		if skipped := r.stderr[:len(r.stderr)-len(stderr)]; len(skipped) > 0 || len(r.stderrCarry) > 0 {
			split := append(append(make([]byte, 0, len(r.stderrCarry)+len(skipped)), r.stderrCarry...), skipped...)
			if !utf8.Valid(split) || len(bytes.TrimSpace(split)) > 0 {
				truncated = true
			}
		}
	}
	msg := strings.TrimSpace(string(stderr))
	if len(msg) > excerptLimit {
		msg = msg[len(msg)-excerptLimit:]
		for len(msg) > 0 && !utf8.RuneStart(msg[0]) {
			msg = msg[1:]
		}
		truncated = true
	}
	if msg == "" {
		return localError(connect.CodeInternal, fmt.Errorf("sandrun: the guest %s command exited with code %d", op, r.exitCode))
	}
	if truncated {
		msg = "..." + msg
	}
	return localError(connect.CodeInternal, fmt.Errorf("sandrun: the guest %s command exited with code %d: %s", op, r.exitCode, msg))
}

func enumText(e interface{ String() string }) string { return strings.ToLower(e.String()) }

// Guest paths.

// guestSep returns the path separator of os.
func guestSep(os sandrunv1.GuestOs) string {
	if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		return `\`
	}
	return "/"
}

// guestIsAbs reports whether p is an absolute path of os.
func guestIsAbs(os sandrunv1.GuestOs, p string) bool {
	if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		unc := len(p) >= 2 && isWindowsPathSeparator(p[0]) && isWindowsPathSeparator(p[1])
		// The root local device prefix `\??\` is absolute only when a rooted
		// drive follows (`\??\C:\x`). A bare `\??\x` stays relative.
		if rest, ok := strings.CutPrefix(p, `\??\`); ok {
			return isWindowsDriveRooted(rest)
		}
		return isWindowsDriveRooted(p) || unc
	}
	return strings.HasPrefix(p, "/")
}

// isWindowsDriveRooted reports whether p starts with a drive letter, a colon
// and a path separator.
func isWindowsDriveRooted(p string) bool {
	return len(p) >= 3 && isASCIILetter(p[0]) && p[1] == ':' && isWindowsPathSeparator(p[2])
}

func isWindowsPathSeparator(b byte) bool { return b == '\\' || b == '/' }

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// guestTrim removes trailing separators of p, but keeps a root.
func guestTrim(os sandrunv1.GuestOs, p string) string {
	cut := "/"
	if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		cut = `\/`
	}
	t := strings.TrimRight(p, cut)
	if t == "" || (os == sandrunv1.GuestOs_GUEST_OS_WINDOWS && len(t) == 2 && t[1] == ':') {
		return p
	}
	return t
}

// guestJoin joins the workspace path and a slash-separated relative path.
func guestJoin(os sandrunv1.GuestOs, base, rel string) string {
	base = guestTrim(os, base)
	rel = strings.TrimLeft(rel, "/")
	if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		rel = strings.ReplaceAll(rel, "/", `\`)
	}
	if rel == "" || rel == "." {
		return base
	}
	if strings.HasSuffix(base, guestSep(os)) {
		return base + rel
	}
	return base + guestSep(os) + rel
}

// guestResolve returns p as an absolute guest path: p itself when it is
// absolute, otherwise p relative to the workspace path.
func guestResolve(s *sandrunv1.DevSession, p string) string {
	if guestIsAbs(s.GetGuestOs(), p) {
		return p
	}
	return guestJoin(s.GetGuestOs(), s.GetWorkspacePath(), p)
}

// guestSibling returns the path next to the workspace: the workspace path
// without trailing separators followed by suffix.
func guestSibling(s *sandrunv1.DevSession, suffix string) string {
	return guestTrim(s.GetGuestOs(), s.GetWorkspacePath()) + suffix
}

// Limits of the guest file names that sync and download create next to the
// workspace path.
const (
	// guestFileNameLimit is the file name limit of the guest filesystems:
	// 255 bytes (ext4, APFS) or 255 UTF-16 code units (NTFS). Counting UTF-8
	// bytes is at least as strict for every guest.
	guestFileNameLimit = 255
	// guestSiblingSuffixLimit is the length of the longest suffix that sync
	// and download add to the workspace name: `.sandrun-sync-` (14), a UUID
	// (36) and `.replace-alias` (14). The longer of the download archive
	// `.sandrun-download-<uuid>.tar` is 58.
	guestSiblingSuffixLimit = 64
	// workspaceFinalSegmentLimit is the largest final segment of a workspace
	// path in UTF-8 bytes. Keep it equal to MaxWorkspaceFinalSegment in
	// servers/sandrun-api/internal/profile/validate.go.
	workspaceFinalSegmentLimit = guestFileNameLimit - guestSiblingSuffixLimit
)

// checkWorkspaceSiblingNames reports a failed_precondition error when the
// final segment of the workspace path leaves no room for the sibling names
// of sync and download. The control plane rejects such a segment in new and
// updated profiles, but a profile that an earlier version saved can still
// have one, and the guest would fail it only when it creates the lock.
func checkWorkspaceSiblingNames(s *sandrunv1.DevSession) error {
	base := guestTrim(s.GetGuestOs(), s.GetWorkspacePath())
	last := base
	if i := strings.LastIndexAny(base, guestSeparators(s.GetGuestOs())); i >= 0 {
		last = base[i+1:]
	}
	if len(last) <= workspaceFinalSegmentLimit {
		return nil
	}
	return localError(connect.CodeFailedPrecondition, fmt.Errorf(
		"sandrun: the final segment of the workspace path %s has %d bytes, more than the limit of %d bytes that leaves room for the sync file names next to it; change the workspace path of the runner profile",
		s.GetWorkspacePath(), len(last), workspaceFinalSegmentLimit))
}

// guestSeparators returns the path separators of the guest OS.
func guestSeparators(os sandrunv1.GuestOs) string {
	if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		return `\/`
	}
	return "/"
}

// errNoWorkspace reports a dev session without a workspace path.
var errNoWorkspace = errors.New("sandrun: the dev session has no workspace path")
