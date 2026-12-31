// SPDX-License-Identifier: Apache-2.0

package term

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestSafeText(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"plain 한글 　x":   "plain 한글 　x",
		"a\nb\r\tc":     `a\nb\r\tc`,
		"\x1b[31m\x7f":  `\x1b[31m\x7f`,
		"\u202e\u2028":  `\u202e\u2028`,
		"\xff":          `\xff`,
		"\U000e0001end": `\U000e0001end`,
	} {
		if got := SafeText(in); got != want {
			t.Errorf("SafeText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLogHandlerEscapesAndFilters(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	l := slog.New(NewLogHandler(&b, false, slog.LevelInfo)).With("id", "a\nb")
	l.Debug("hidden")
	l.Info("done\x1b", "k", 1)
	if got := b.String(); !strings.HasSuffix(got, " INFO done\\x1b id=a\\nb k=1\n") || strings.Count(got, "\n") != 1 {
		t.Fatalf("log %q", got)
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestStickyWriterReportsAShortWrite(t *testing.T) {
	t.Parallel()
	w := &StickyWriter{W: shortWriter{}}
	_, _ = w.Write([]byte("abc"))
	if !errors.Is(w.Err, io.ErrShortWrite) {
		t.Fatalf("error %v", w.Err)
	}
}
