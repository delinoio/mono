// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"

	"golang.org/x/text/width"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func (a *app) paint(code, s string) string { return term.Paint(a.color, code, s) }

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

// printMessage prints m as JSON, or as key-value lines in text mode.
func (a *app) printMessage(m proto.Message) error {
	if a.fmt == FormatJSON {
		b, err := protoview.JSON.Marshal(m)
		if err != nil {
			return err
		}
		return writeAll(a.env.Stdout, append(b, '\n'))
	}
	return a.printFields(a.env.Stdout, m)
}

// printFields prints the populated fields of m as "key: value" lines.
func (a *app) printFields(w io.Writer, m proto.Message) error {
	v, err := protoview.Value(m)
	if err != nil {
		return err
	}
	if d, ok := m.(*ownsandv1.Device); ok && (d.HostLoad != nil || d.State == ownsandv1.DeviceState_DEVICE_STATE_ONLINE) {
		// Proto JSON omits false, but an online device can be accepting work.
		v["new_work_paused"] = d.NewWorkPaused
	}
	if p, ok := m.(*ownsandv1.WarmPool); ok {
		v["ready_count"], v["creating_count"], v["target_count"] = p.ReadyCount, p.CreatingCount, p.TargetCount
	}
	for _, l := range protoview.Fields(v) {
		line := fmt.Sprintf("%s: %s\n", a.paint(term.Cyan, term.SafeText(l[0])), term.SafeText(l[1]))
		if err := writeAll(w, []byte(line)); err != nil {
			return err
		}
	}
	return nil
}

// displayWidth counts terminal cells in escaped text. It follows the
// two-cell emoji model that current terminals use, without a grapheme library:
// a base character with an emoji presentation selector (U+FE0F) or an emoji
// modifier (U+1F3FB..U+1F3FF) is one two-cell cluster, the selector also widens
// a narrow character with a registered emoji variation sequence that is not in
// isEmojiBase (for example U+25B6), characters that a zero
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
	// inHangul is true while the open base is a Hangul leading jamo or syllable,
	// or a continuation jamo that already continued one, so that a following
	// vowel or trailing jamo continues the syllable. A lone vowel or trailing
	// jamo does not open it: each lone jamo takes its own cell. Combining marks
	// keep it open.
	inHangul := false
	// widenable is true when the previous rune is a narrow character with a
	// registered emoji variation sequence, which U+FE0F makes two cells wide.
	widenable := false
	for _, r := range s {
		wasJoined, wasOpenFlag, wasKeycap, wasHangul := joined, openFlag, keycap, inHangul
		wasWidenable := widenable
		joined, openFlag, keycap, inHangul, widenable = false, false, keycapNone, false, false
		switch {
		case r == emojiPresentationSelector && wasWidenable:
			cells++
			clusterWidth = 2
			continue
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
		inHangul = isHangulLeading(r) || isHangulSyllable(r)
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
		widenable = w == 1 && term.IsEmojiVariationBase(r)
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
			escaped := term.SafeText(value)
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
		_, err := fmt.Fprintf(a.env.Stderr, "More results: pass --page-token %s\n", term.SafeText(next))
		return err
	}
	return nil
}

// printSecret prints a newly issued secret once: in text mode the secret
// alone on standard output and the other fields on standard error; in JSON
// mode one object with both on standard output.
func (a *app) printSecret(meta proto.Message, secretField, secret string) error {
	if a.fmt == FormatJSON {
		v, err := protoview.Value(meta)
		if err != nil {
			return err
		}
		v[secretField] = secret
		return writeJSON(a.env.Stdout, v)
	}
	// The server issued the secret and shows it only once, so the secret goes
	// to standard output first: a stalled or failing writer of standard error
	// must neither delay it nor stop it. The fields and the warning follow on
	// standard error. A failure to write standard output is returned first,
	// including a writer that takes fewer bytes than given without an error;
	// otherwise the first error of the standard error writes is returned.
	outErr := writeAll(a.env.Stdout, []byte(secret+"\n"))
	metaErr := a.printFields(a.env.Stderr, meta)
	if metaErr == nil {
		_, metaErr = fmt.Fprintln(a.env.Stderr, a.paint(term.Yellow, "The secret is shown once; store it now."))
	}
	if outErr != nil {
		return outErr
	}
	return metaErr
}
