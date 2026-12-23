// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
)

func (a *app) paint(code, s string) string {
	if !a.color || s == "" {
		return s
	}
	return code + s + ansiReset
}

func (a *app) bold(s string) string { return a.paint(ansiBold, s) }

// safeText returns s with every character that could change how a terminal
// or a line-oriented reader shows the text replaced by an escape: control
// characters (including ESC, BEL, CR, LF and TAB) as \n, \r, \t or \xNN,
// other non-printable runes (for example bidirectional overrides, line
// separators and unassigned code points) as \uXXXX or \UXXXXXXXX, and each
// byte of invalid UTF-8 as \xNN. Printable runes, including non-ASCII text,
// and spaces pass through unchanged. Text mode applies it to every value that
// the server or the user can fill, so that such a value cannot forge a line,
// move the cursor or inject a terminal sequence. --format json keeps the
// exact values because JSON encoding already escapes them.
func safeText(s string) string {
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

// plainRune reports whether safeText prints r as it is: a printable rune or a
// space separator (for example the ideographic space of CJK text).
func plainRune(r rune) bool {
	return unicode.IsPrint(r) || unicode.Is(unicode.Zs, r)
}

var jsonOpts = protojson.MarshalOptions{UseProtoNames: true}

// writeAll writes b to w in one call and returns the write error. A writer
// that takes fewer bytes than given without an error did not write the result,
// so writeAll reports io.ErrShortWrite for it, as io.Writer requires of a
// writer and as io.Copy does.
func writeAll(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err == nil && n < len(b) {
		return io.ErrShortWrite
	}
	return err
}

// writeJSON writes one JSON value and a newline.
func writeJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeAll(w, append(b, '\n'))
}

// protoValue returns m as a generic JSON value. Numbers stay json.Number so
// that they keep the exact decimal text of the protobuf JSON mapping: a
// float64 would print as an exponent (for example 1e+06) in text mode.
func protoValue(m proto.Message) (map[string]any, error) {
	b, err := jsonOpts.Marshal(m)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	out := map[string]any{}
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// printMessage prints m as JSON, or as key-value lines in text mode.
func (a *app) printMessage(m proto.Message) error {
	if a.fmt == FormatJSON {
		b, err := jsonOpts.Marshal(m)
		if err != nil {
			return err
		}
		return writeAll(a.env.Stdout, append(b, '\n'))
	}
	return a.printFields(a.env.Stdout, m)
}

// printFields prints the populated fields of m as "key: value" lines.
func (a *app) printFields(w io.Writer, m proto.Message) error {
	v, err := protoValue(m)
	if err != nil {
		return err
	}
	var lines [][2]string
	flatten("", v, &lines)
	sort.SliceStable(lines, func(i, j int) bool { return lines[i][0] < lines[j][0] })
	for _, l := range lines {
		line := fmt.Sprintf("%s: %s\n", a.paint(ansiCyan, safeText(l[0])), safeText(l[1]))
		if err := writeAll(w, []byte(line)); err != nil {
			return err
		}
	}
	return nil
}

// stickyWriter wraps a writer for a sequence of writes whose error is checked
// once at the end: it remembers the first error and drops every later write.
// A short write without an error counts as a failed write (io.ErrShortWrite).
type stickyWriter struct {
	w   io.Writer
	err error
}

func (s *stickyWriter) Write(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	n, err := s.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	s.err = err
	return n, err
}

func flatten(prefix string, v any, out *[][2]string) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			flatten(key, x, out)
		}
	case []any:
		parts := make([]string, 0, len(t))
		simple := true
		for _, x := range t {
			switch x.(type) {
			case map[string]any, []any:
				simple = false
			}
			parts = append(parts, scalarText(x))
		}
		if simple {
			*out = append(*out, [2]string{prefix, strings.Join(parts, ", ")})
			return
		}
		for i, x := range t {
			flatten(fmt.Sprintf("%s[%d]", prefix, i), x, out)
		}
	default:
		*out = append(*out, [2]string{prefix, scalarText(t)})
	}
}

// scalarText formats a JSON scalar of protoValue for text mode. A json.Number
// prints its literal, so an integer never takes the exponent form.
func scalarText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	}
	return fmt.Sprint(v)
}

// enumName returns the lowercase value name of an enum without its prefix.
func enumName(e protoreflect.Enum) string {
	d := e.Descriptor().Values().ByNumber(e.Number())
	if d == nil {
		return fmt.Sprint(e.Number())
	}
	name := string(d.Name())
	prefix := strings.ToUpper(camelToSnake(string(e.Descriptor().Name()))) + "_"
	name = strings.TrimPrefix(name, prefix)
	return strings.ReplaceAll(strings.ToLower(name), "_", "-")
}

func camelToSnake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func ts(t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}
	return t.AsTime().UTC().Format(time.RFC3339)
}

// displayWidth counts terminal cells in escaped text. It follows the
// two-cell emoji model that current terminals use, without a grapheme library:
// a base character with an emoji presentation selector (U+FE0F) or an emoji
// modifier (U+1F3FB..U+1F3FF) is one two-cell cluster, characters that a zero
// width joiner (U+200D) joins to an emoji extend that cluster at no cost, two
// regional indicators form one two-cell flag, and a fully qualified keycap (a
// digit, "#" or "*" followed by U+FE0F and U+20E3) is one two-cell cluster. An
// unqualified keycap (without U+FE0F) keeps the width of its base character.
// Vowel and trailing jamo (U+1160..U+11FF, U+D7B0..U+D7FF) that follow a
// Hangul leading jamo or syllable continue that syllable and add no cells, so
// a decomposed syllable measures like its precomposed form. A lone vowel or
// trailing jamo keeps one cell.
func displayWidth(s string) int {
	cells := 0
	// clusterWidth is the width of the emoji cluster that the previous runes
	// formed. It is zero when the previous rune is not an emoji base.
	clusterWidth := 0
	joined := false   // the previous rune was a ZWJ that followed an emoji
	openFlag := false // the previous rune was an unpaired regional indicator
	// keycap tracks a possible keycap sequence: the previous rune was a keycap
	// base, or a keycap base followed by the presentation selector.
	keycap := keycapNone
	// inHangul is true while the open base is a Hangul leading jamo, syllable
	// or continuation jamo, so that a following vowel or trailing jamo continues
	// the syllable. Combining marks keep it open.
	inHangul := false
	for _, r := range s {
		wasJoined, wasOpenFlag, wasKeycap, wasHangul := joined, openFlag, keycap, inHangul
		joined, openFlag, keycap, inHangul = false, false, keycapNone, false
		switch {
		case r == emojiPresentationSelector && wasKeycap == keycapBase:
			// Wait for U+20E3 before widening: a base and a lone selector
			// stay one cell wide.
			keycap = keycapSelected
			continue
		case r == keycapEnclosure && wasKeycap == keycapSelected:
			// The base already counted one cell; the enclosing keycap makes
			// the whole cluster two cells wide.
			cells++
			continue
		case r == zeroWidthJoiner:
			joined = clusterWidth > 0
			continue
		case r == emojiPresentationSelector || isEmojiModifier(r):
			if clusterWidth > 0 {
				// The selector or modifier turns a narrow base into a
				// two-cell emoji and adds nothing to a wide one.
				if clusterWidth < 2 {
					cells += 2 - clusterWidth
					clusterWidth = 2
				}
				continue
			}
		case isRegionalIndicator(r):
			if wasOpenFlag {
				clusterWidth = 0
				continue
			}
			openFlag = true
			clusterWidth = 2
			cells += 2
			continue
		case wasJoined && isEmojiBase(r):
			// A joined emoji extends the current cluster.
			clusterWidth = 2
			continue
		}
		if isHangulContinuation(r) && wasHangul {
			inHangul = true
			continue
		}
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
			inHangul = wasHangul
			continue
		}
		w := 1
		inHangul = isHangulLeading(r) || isHangulSyllable(r) || isHangulContinuation(r)
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth:
			w = 2
		}
		cells += w
		if isEmojiBase(r) {
			clusterWidth = w
		} else {
			clusterWidth = 0
		}
		if isKeycapBase(r) {
			keycap = keycapBase
		}
	}
	return cells
}

// isHangulLeading reports the leading consonant jamo (Hangul Jamo and Jamo
// Extended-A), which begin a decomposed syllable.
func isHangulLeading(r rune) bool {
	return (r >= 0x1100 && r <= 0x115f) || (r >= 0xa960 && r <= 0xa97c)
}

// isHangulContinuation reports vowel and trailing jamo, which continue a syllable.
func isHangulContinuation(r rune) bool {
	return (r >= 0x1160 && r <= 0x11ff) || (r >= 0xd7b0 && r <= 0xd7ff)
}

// isHangulSyllable reports a precomposed Hangul syllable.
func isHangulSyllable(r rune) bool { return r >= 0xac00 && r <= 0xd7a3 }

const (
	zeroWidthJoiner           = '\u200d'
	emojiPresentationSelector = '\ufe0f'
	keycapEnclosure           = '\u20e3'
)

// keycapState is the progress through a keycap sequence in displayWidth.
type keycapState int

const (
	keycapNone     keycapState = iota // the previous rune is not part of a keycap
	keycapBase                        // the previous rune is a keycap base
	keycapSelected                    // the previous runes are a keycap base and U+FE0F
)

// isKeycapBase reports whether r can start a keycap sequence.
func isKeycapBase(r rune) bool { return (r >= '0' && r <= '9') || r == '#' || r == '*' }

func isEmojiModifier(r rune) bool { return r >= 0x1f3fb && r <= 0x1f3ff }

func isRegionalIndicator(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }

// isEmojiBase reports whether r can start an emoji sequence. The ranges cover
// the pictographic blocks and the few isolated emoji code points; they do not
// need to be exhaustive because a sequence needs a joiner, a selector or a
// modifier to change the width.
func isEmojiBase(r rune) bool {
	switch {
	case r >= 0x1f300 && r <= 0x1faff, // pictographs, emoticons, transport, supplemental symbols
		r >= 0x2600 && r <= 0x27bf, // miscellaneous symbols and dingbats
		r >= 0x2300 && r <= 0x23ff, // miscellaneous technical
		r >= 0x2190 && r <= 0x21ff, // arrows
		r >= 0x2b00 && r <= 0x2bff: // miscellaneous symbols and arrows
		return true
	}
	switch r {
	case 0xa9, 0xae, 0x203c, 0x2049, 0x2122, 0x2139, 0x24c2, 0x3030, 0x303d, 0x3297, 0x3299:
		return true
	}
	return false
}

// printTable aligns escaped cells in text mode and returns the first write error.
func (a *app) printTable(w io.Writer, headers []string, rows [][]string) error {
	type cell struct {
		text  string
		width int
		gap   int
	}
	table := make([][]cell, len(rows)+1)
	columnCount := 0
	for i := range table {
		row := headers
		if i > 0 {
			row = rows[i-1]
		}
		cells := make([]cell, len(row))
		for j, value := range row {
			escaped := safeText(value)
			cells[j] = cell{text: escaped, width: displayWidth(escaped)}
		}
		table[i] = cells
		columnCount = max(columnCount, len(cells))
	}

	// As with tabwriter, consecutive rows share a column width up to a row
	// where that column is the last cell or is missing.
	const minGap = 2
	for col := 0; col+1 < columnCount; col++ {
		for start := 0; start < len(table); {
			end, widest := start, 0
			for end < len(table) && col+1 < len(table[end]) {
				widest = max(widest, table[end][col].width)
				end++
			}
			for _, row := range table[start:end] {
				row[col].gap = widest - row[col].width + minGap
			}
			start = end + 1
		}
	}

	for _, row := range table {
		var line strings.Builder
		for _, c := range row {
			line.WriteString(c.text)
			line.WriteString(strings.Repeat(" ", c.gap))
		}
		line.WriteByte('\n')
		n, err := io.WriteString(w, line.String())
		if err != nil {
			return err
		}
		if n != line.Len() {
			return io.ErrShortWrite
		}
	}
	return nil
}

// printList prints a list response: JSON as the whole message, text as a
// table and the next page token on standard error.
func (a *app) printList(m proto.Message, next string, headers []string, rows [][]string) error {
	if a.fmt == FormatJSON {
		return a.printMessage(m)
	}
	if a.color {
		for i := range headers {
			headers[i] = strings.ToUpper(headers[i])
		}
	}
	if err := a.printTable(a.env.Stdout, headers, rows); err != nil {
		return err
	}
	if next != "" {
		_, err := fmt.Fprintf(a.env.Stderr, "More results: pass --page-token %s\n", safeText(next))
		return err
	}
	return nil
}

// printSecret prints a newly issued secret once: in text mode the secret
// alone on standard output and the other fields on standard error; in JSON
// mode one object with both on standard output.
func (a *app) printSecret(meta proto.Message, secretField, secret string) error {
	if a.fmt == FormatJSON {
		v, err := protoValue(meta)
		if err != nil {
			return err
		}
		v[secretField] = secret
		return writeJSON(a.env.Stdout, v)
	}
	// The server issued the secret and shows it only once, so the secret goes
	// to standard output first: a stalled or failing writer of standard error
	// must neither delay it nor stop it. The fields and the warning follow on
	// standard error. A failure to write standard output is returned first;
	// otherwise the first error of the standard error writes is returned.
	_, outErr := fmt.Fprintln(a.env.Stdout, secret)
	metaErr := a.printFields(a.env.Stderr, meta)
	if metaErr == nil {
		_, metaErr = fmt.Fprintln(a.env.Stderr, a.paint(ansiYellow, "The secret is shown once; store it now."))
	}
	if outErr != nil {
		return outErr
	}
	return metaErr
}

// logHandler writes --verbose records as colored text lines.
type logHandler struct {
	mu    *sync.Mutex
	w     io.Writer
	color bool
	attrs []slog.Attr
}

func newLogHandler(w io.Writer, color bool) *logHandler {
	return &logHandler{mu: &sync.Mutex{}, w: w, color: color}
}

func (h *logHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *logHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	// The message and every attribute key and value can carry text that the
	// server or the user supplied (for example a sandbox ID or an error), so
	// they go through the text escape rule before the color codes are added.
	level := r.Level.String()
	if h.color {
		code := ansiDim
		switch {
		case r.Level >= slog.LevelError:
			code = ansiRed
		case r.Level >= slog.LevelWarn:
			code = ansiYellow
		case r.Level >= slog.LevelInfo:
			code = ansiGreen
		}
		level = code + level + ansiReset
	}
	fmt.Fprintf(&b, "%s %s %s", r.Time.Format("15:04:05.000"), level, safeText(r.Message))
	write := func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%s", safeText(a.Key), safeText(a.Value.String()))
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
	return &logHandler{mu: h.mu, w: h.w, color: h.color, attrs: append(append([]slog.Attr(nil), h.attrs...), attrs...)}
}

func (h *logHandler) WithGroup(string) slog.Handler { return h }
