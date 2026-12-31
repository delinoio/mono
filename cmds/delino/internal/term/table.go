// SPDX-License-Identifier: Apache-2.0

package term

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

const (
	zeroWidthJoiner        = '\u200d'
	variationSelectorText  = '\ufe0e'
	variationSelectorEmoji = '\ufe0f'
	// combiningEnclosingKeycap closes a fully qualified keycap sequence: a
	// digit, # or * followed by U+FE0F and this mark. Terminals draw it as
	// one two-cell emoji.
	combiningEnclosingKeycap = '\u20e3'
)

// isKeycapBase reports the characters that start a keycap sequence.
func isKeycapBase(r rune) bool { return (r >= '0' && r <= '9') || r == '#' || r == '*' }

// isNarrowEmojiBase reports a narrow base that U+FE0F widens to two cells:
// a character with a registered emoji variation sequence. Other characters,
// such as U+2801, keep their width because U+FE0F does not change how
// terminals draw them.
func isNarrowEmojiBase(r rune) bool { return IsEmojiVariationBase(r) }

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
// U+FE0F widens a narrow character with a registered emoji variation sequence
// (including U+00A9 and U+00AE) to two cells, a fully qualified keycap (a digit, # or * with U+FE0F and U+20E3)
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
		inHangul = isHangulLeading(r) || isHangulSyllable(r)
	}
	return cells
}

// PrintTable aligns escaped text in terminal cells and returns the first write error.
func PrintTable(w io.Writer, headers []string, rows [][]string) error {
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
			text := SafeText(value)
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
