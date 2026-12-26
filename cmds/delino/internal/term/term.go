// SPDX-License-Identifier: Apache-2.0

// Package term holds the terminal output rules that every delino command
// shares: colors, the escaping of untrusted text and the log format.
package term

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// ANSI codes of the text output.
const (
	Reset  = "\x1b[0m"
	Bold   = "\x1b[1m"
	Dim    = "\x1b[2m"
	Red    = "\x1b[31m"
	Green  = "\x1b[32m"
	Yellow = "\x1b[33m"
	Cyan   = "\x1b[36m"
)

// EnvNoColor turns color off when it is set to a non-empty value, as the
// no-color.org convention says. An empty value counts as unset.
const EnvNoColor = "NO_COLOR"

// Paint wraps s in the color code when color is on.
func Paint(color bool, code, s string) string {
	if !color || s == "" {
		return s
	}
	return code + s + Reset
}

// SafeText returns s with every character that could change how a terminal
// or a line-oriented reader shows the text replaced by an escape: control
// characters (including ESC, BEL, CR, LF and TAB) as \n, \r, \t or \xNN,
// other non-printable runes (for example bidirectional overrides, line
// separators and unassigned code points) as \uXXXX or \UXXXXXXXX, and each
// byte of invalid UTF-8 as \xNN. Printable runes, including non-ASCII text,
// and spaces pass through unchanged. Text mode applies it to every value that
// a server or the user can fill, so that such a value cannot forge a line,
// move the cursor or inject a terminal sequence.
func SafeText(s string) string {
	clean := utf8.ValidString(s)
	for _, r := range s {
		if !plainRune(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size <= 1:
			fmt.Fprintf(&b, "\\x%02x", s[i])
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			fmt.Fprintf(&b, "\\x%02x", r)
		case !plainRune(r):
			if r > 0xffff {
				fmt.Fprintf(&b, "\\U%08x", r)
			} else {
				fmt.Fprintf(&b, "\\u%04x", r)
			}
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

// plainRune reports whether SafeText prints r as it is: a printable rune or a
// space separator (for example the ideographic space of CJK text).
func plainRune(r rune) bool {
	return unicode.IsPrint(r) || unicode.Is(unicode.Zs, r)
}

// StickyWriter wraps a writer for a sequence of writes whose error is checked
// once at the end: it remembers the first error and drops every later write.
// A short write without an error counts as a failed write (io.ErrShortWrite).
type StickyWriter struct {
	W   io.Writer
	Err error
}

func (s *StickyWriter) Write(p []byte) (int, error) {
	if s.Err != nil {
		return 0, s.Err
	}
	n, err := s.W.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	s.Err = err
	return n, err
}

// logHandler writes log records as colored text lines.
type logHandler struct {
	mu    *sync.Mutex
	w     io.Writer
	color bool
	level slog.Level
	attrs []slog.Attr
}

// NewLogHandler returns a handler that writes each record of at least level
// as one line to w.
func NewLogHandler(w io.Writer, color bool, level slog.Level) slog.Handler {
	return &logHandler{mu: &sync.Mutex{}, w: w, color: color, level: level}
}

func (h *logHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *logHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	code := Dim
	switch {
	case r.Level >= slog.LevelError:
		code = Red
	case r.Level >= slog.LevelWarn:
		code = Yellow
	case r.Level >= slog.LevelInfo:
		code = Green
	}
	// The message and every attribute key and value can carry text that a
	// server or the user supplied (for example a sandbox ID or an error), so
	// they go through the text escape rule.
	fmt.Fprintf(&b, "%s %s %s", r.Time.Format("15:04:05.000"), Paint(h.color, code, r.Level.String()), SafeText(r.Message))
	write := func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%s", SafeText(a.Key), SafeText(fmt.Sprint(a.Value.Resolve())))
		return true
	}
	for _, a := range h.attrs {
		write(a)
	}
	r.Attrs(write)
	b.WriteByte('\n')
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.w, b.String())
	return err
}

func (h *logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	next.attrs = append(append([]slog.Attr(nil), h.attrs...), attrs...)
	return &next
}

func (h *logHandler) WithGroup(string) slog.Handler { return h }
