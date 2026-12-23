// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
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

// safeText escapes control characters, nonprintable Unicode and invalid UTF-8
// bytes so a text field cannot change terminal state or add a line or column.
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
		case r == utf8.RuneError && size == 1:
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

func plainRune(r rune) bool {
	return unicode.IsPrint(r) || unicode.Is(unicode.Zs, r)
}

var jsonOpts = protojson.MarshalOptions{UseProtoNames: true}

// writeJSON writes one JSON value and a newline.
func writeJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", b)
	return err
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
		_, err = fmt.Fprintf(a.env.Stdout, "%s\n", b)
		return err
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
		if _, err := fmt.Fprintf(w, "%s: %s\n", a.paint(ansiCyan, safeText(l[0])), safeText(l[1])); err != nil {
			return err
		}
	}
	return nil
}

// stickyWriter wraps a writer for a sequence of writes whose error is checked
// once at the end: it remembers the first error and drops every later write.
type stickyWriter struct {
	w   io.Writer
	err error
}

func (s *stickyWriter) Write(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	n, err := s.w.Write(p)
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

const (
	zeroWidthJoiner        = '\u200d'
	variationSelectorText  = '\ufe0e'
	variationSelectorEmoji = '\ufe0f'
	// emojiBaseMin is the first code point of the symbol blocks whose narrow
	// characters (for example U+2708) become wide with U+FE0F. It keeps ASCII
	// and Latin letters from widening.
	emojiBaseMin = 0x203c
	// copyrightSign and registeredSign are narrow emoji bases below
	// emojiBaseMin that U+FE0F widens to two cells.
	copyrightSign  = '\u00a9'
	registeredSign = '\u00ae'
	// combiningEnclosingKeycap closes a fully qualified keycap sequence: a
	// digit, # or * followed by U+FE0F and this mark. Terminals draw it as
	// one two-cell emoji.
	combiningEnclosingKeycap = '\u20e3'
)

// isKeycapBase reports the characters that start a keycap sequence.
func isKeycapBase(r rune) bool { return (r >= '0' && r <= '9') || r == '#' || r == '*' }

// isNarrowEmojiBase reports a narrow base that U+FE0F widens to two cells.
func isNarrowEmojiBase(r rune) bool {
	return r >= emojiBaseMin || r == copyrightSign || r == registeredSign
}

func isEmojiModifier(r rune) bool { return r >= 0x1f3fb && r <= 0x1f3ff }

func isHangulLeading(r rune) bool {
	return (r >= 0x1100 && r <= 0x115f) || (r >= 0xa960 && r <= 0xa97c)
}

// isHangulContinuation reports vowel and trailing jamo, which continue a syllable.
func isHangulContinuation(r rune) bool {
	return (r >= 0x1160 && r <= 0x11ff) || (r >= 0xd7b0 && r <= 0xd7ff)
}

func isHangulSyllable(r rune) bool { return r >= 0xac00 && r <= 0xd7a3 }

// displayWidth counts terminal cells in text that has already been escaped.
// It measures clusters without a segmentation library: combining marks, emoji
// modifiers, zero-width joiners and the element joined by one add no cells,
// U+FE0F widens a narrow emoji base (including U+00A9 and U+00AE) to two
// cells, a fully qualified keycap (a digit, # or * with U+FE0F and U+20E3)
// takes two cells, and vowel or trailing jamo
// that continue a Hangul syllable add no cells (a lone one takes one cell).
func displayWidth(text string) int {
	cells := 0
	var (
		hasBase     bool // a base character is open for continuation
		widenable   bool // the open base is narrow and U+FE0F widens it
		afterJoiner bool // the next element joins the open base
		inHangul    bool // the open base is a Hangul leading jamo or syllable
		keycapBase  bool // the previous character is a keycap base
		keycapVS    bool // the previous character is U+FE0F directly after a keycap base
	)
	for _, r := range text {
		// A keycap needs its base, U+FE0F and U+20E3 to be adjacent, so both
		// flags describe only the previous character.
		afterKeycapBase, afterKeycapVS := keycapBase, keycapVS
		keycapBase, keycapVS = false, false
		switch {
		case r == zeroWidthJoiner:
			afterJoiner = hasBase
			continue
		case r == variationSelectorText:
			continue
		case r == variationSelectorEmoji:
			if hasBase && widenable {
				cells++
				widenable = false
			}
			keycapVS = afterKeycapBase
			continue
		case r == combiningEnclosingKeycap && afterKeycapVS:
			cells++
			continue
		case unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r):
			continue
		case isEmojiModifier(r) && hasBase:
			widenable = false
			continue
		case afterJoiner:
			afterJoiner = false
			widenable = false
			continue
		case isHangulContinuation(r) && inHangul:
			continue
		}
		w := 1
		switch {
		case isHangulLeading(r):
			w = 2
		case isHangulContinuation(r):
			// A lone vowel or trailing jamo keeps one cell.
		default:
			switch width.LookupRune(r).Kind() {
			case width.EastAsianWide, width.EastAsianFullwidth:
				w = 2
			}
		}
		cells += w
		hasBase, afterJoiner = true, false
		widenable = w == 1 && isNarrowEmojiBase(r) && !isHangulContinuation(r)
		keycapBase = isKeycapBase(r)
		inHangul = isHangulLeading(r) || isHangulSyllable(r) || isHangulContinuation(r)
	}
	return cells
}

// printTable aligns escaped text in terminal cells and returns the first write error.
func (a *app) printTable(w io.Writer, headers []string, rows [][]string) error {
	type cell struct {
		text        string
		width       int
		columnWidth *int
	}

	table := make([][]cell, len(rows)+1)
	var columns []*int
	for i, row := range slices.Concat([][]string{headers}, rows) {
		table[i] = make([]cell, len(row))
		// A missing gap ends the column, as it did with tabwriter.
		gaps := max(0, len(row)-1)
		columns = columns[:min(len(columns), gaps)]
		for j, value := range row {
			text := safeText(value)
			if j == gaps {
				table[i][j].text = text
				continue
			}
			if j == len(columns) {
				columns = append(columns, new(int))
			}
			width := displayWidth(text)
			columnWidth := columns[j]
			*columnWidth = max(*columnWidth, width)
			table[i][j] = cell{text: text, width: width, columnWidth: columnWidth}
		}
	}

	const gap = 2
	var line bytes.Buffer
	for _, row := range table {
		for _, cell := range row {
			line.WriteString(cell.text)
			if cell.columnWidth != nil {
				line.WriteString(strings.Repeat(" ", *cell.columnWidth-cell.width+gap))
			}
		}
		line.WriteByte('\n')
		if _, err := line.WriteTo(w); err != nil {
			return err
		}
	}
	return nil
}

// printList prints the whole list response as one JSON object or a text table.
func (a *app) printList(m proto.Message, headers []string, rows [][]string) error {
	if a.fmt == FormatJSON {
		value, err := protoValue(m)
		if err != nil {
			return err
		}
		// Protobuf JSON omits empty lists. Restore the top-level arrays only.
		message := m.ProtoReflect()
		fields := message.Descriptor().Fields()
		for i := range fields.Len() {
			field := fields.Get(i)
			if field.IsList() && !message.Has(field) {
				value[string(field.Name())] = []any{}
			}
		}
		return writeJSON(a.env.Stdout, value)
	}
	if a.color {
		headers = slices.Clone(headers)
		for i := range headers {
			headers[i] = strings.ToUpper(headers[i])
		}
	}
	return a.printTable(a.env.Stdout, headers, rows)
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
	// The server issued the secret and shows it only once, so a failure to
	// write the fields on standard error must not stop the secret from
	// reaching standard output. The first error is returned after both writes.
	metaErr := a.printFields(a.env.Stderr, meta)
	if metaErr == nil {
		_, metaErr = fmt.Fprintln(a.env.Stderr, a.paint(ansiYellow, "The secret is shown once; store it now."))
	}
	if _, err := fmt.Fprintln(a.env.Stdout, secret); err != nil {
		return err
	}
	return metaErr
}

// logHandler writes log records as colored text lines.
type logHandler struct {
	mu    *sync.Mutex
	w     io.Writer
	color bool
	level slog.Level
	attrs []slog.Attr
}

func newLogHandler(w io.Writer, color bool, level slog.Level) *logHandler {
	return &logHandler{mu: &sync.Mutex{}, w: w, color: color, level: level}
}

func (h *logHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *logHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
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
		// Values such as the configured organization are user-controlled, so
		// escape them to keep each record on one physical line.
		fmt.Fprintf(&b, " %s=%s", safeText(a.Key), safeText(fmt.Sprint(a.Value.Resolve())))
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
	return &logHandler{mu: h.mu, w: h.w, color: h.color, level: h.level, attrs: append(append([]slog.Attr(nil), h.attrs...), attrs...)}
}

func (h *logHandler) WithGroup(string) slog.Handler { return h }
