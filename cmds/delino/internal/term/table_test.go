// SPDX-License-Identifier: Apache-2.0

package term

import "testing"

func TestDisplayWidth(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		text string
		want int
	}{
		{"ASCII", "abc", 3},
		{"Han", "漢字", 4},
		{"fullwidth Latin", "ＡＢ", 4},
		{"combining mark", "cafe\u0301", 4},
		{"emoji with skin tone", "👍🏽", 2},
		{"emoji ZWJ family", "👨\u200d👩\u200d👧", 2},
		{"narrow emoji with presentation selector", "✈\ufe0f", 2},
		{"narrow emoji without selector", "✈", 1},
		{"ASCII with presentation selector", "1\ufe0f", 1},
		{"text presentation selector", "✈\ufe0e", 1},
		{"keycap digit", "1\ufe0f\u20e3", 2},
		{"keycap zero", "0\ufe0f\u20e3", 2},
		{"keycap number sign", "#\ufe0f\u20e3", 2},
		{"keycap asterisk", "*\ufe0f\u20e3", 2},
		{"keycap followed by digit", "1\ufe0f\u20e32", 3},
		{"two keycaps", "1\ufe0f\u20e32\ufe0f\u20e3", 4},
		{"keycap without selector", "1\u20e3", 1},
		{"keycap with text selector", "1\ufe0e\u20e3", 1},
		{"keycap with repeated selector", "1\ufe0f\ufe0f\u20e3", 1},
		{"keycap with a mark before the selector", "1\u0301\ufe0f\u20e3", 1},
		{"keycap with a mark before the enclosing mark", "1\ufe0f\u0301\u20e3", 1},
		{"plain digit", "1", 1},
		{"enclosing keycap after a letter", "a\ufe0f\u20e3", 1},
		{"enclosing circle after a digit", "1\ufe0f\u20dd", 1},
		{"lone enclosing keycap", "\u20e3", 0},
		{"copyright with presentation selector", "\u00a9\ufe0f", 2},
		{"registered with presentation selector", "\u00ae\ufe0f", 2},
		{"bare copyright", "\u00a9", 1},
		{"bare registered", "\u00ae", 1},
		{"copyright with text selector", "\u00a9\ufe0e", 1},
		{"registered with text selector", "\u00ae\ufe0e", 1},
		{"copyright with repeated selector", "\u00a9\ufe0f\ufe0f", 2},
		{"copyright with a mark before the selector", "\u00a9\u0301\ufe0f", 2},
		{"Latin letter with presentation selector", "e\ufe0f", 1},
		{"trademark with presentation selector", "\u2122\ufe0f", 2},
		{"lone presentation selector", "\ufe0f", 0},
		{"Braille without selector", "\u2801", 1},
		{"Braille with presentation selector", "\u2801\ufe0f", 1},
		{"Braille with text selector", "\u2801\ufe0e", 1},
		{"Braille then airplane with selector", "\u2801\ufe0f\u2708\ufe0f", 3},
		{"narrow non-emoji symbol with selector", "\u2022\ufe0f", 1},
		{"narrow Latin Extended letter with selector", "\u2c7e\ufe0f", 1},
		{"astral emoji base with selector", "\U0001f321\ufe0f", 2},
		{"astral non-emoji with selector", "\U00010000\ufe0f", 1},
		{"precomposed Hangul", "한", 2},
		{"two-jamo syllable", "\u1112\u1161", 2},
		{"three-jamo syllable", "\u1112\u1161\u11ab", 2},
		{"syllable with trailing jamo", "한\u11a8", 2},
		{"lone vowel jamo", "\u1161", 1},
		{"lone trailing jamo", "\u11ab", 1},
		{"lone vowel then trailing jamo", "\u1161\u11a8", 2},
		{"two lone trailing jamo", "\u11a8\u11a8", 2},
		{"two lone vowel jamo", "\u1161\u1161", 2},
		{"two lone extended jamo", "\ud7b0\ud7b1", 2},
		{"trailing jamo after ASCII", "a\u11a8\u11a8", 3},
		{"extended leading jamo", "\ua960\u1161", 2},
		{"extended vowel jamo", "\u1100\ud7b0", 2},
		{"empty", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := displayWidth(tc.text); got != tc.want {
				t.Fatalf("displayWidth(%q) = %d, want %d", tc.text, got, tc.want)
			}
		})
	}
}
