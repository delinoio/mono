// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestSafeText(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"empty", "", ""},
		{"ASCII", "plain \\ text", "plain \\ text"},
		{"printable Unicode", "한국어 café 日本語　x 😀 �", "한국어 café 日本語　x 😀 �"},
		{"escape", "a\x1b[31mred\x1b[0m", "a\\x1b[31mred\\x1b[0m"},
		{"bell", "a\x07b", "a\\x07b"},
		{"carriage return", "a\rb", "a\\rb"},
		{"newline", "a\nb", "a\\nb"},
		{"tab", "a\tb", "a\\tb"},
		{"NUL and DEL", "\x00\x7f", "\\x00\\x7f"},
		{"C1 control", "a\u009bb", "a\\x9bb"},
		{"line and paragraph separators", "a\u2028b\u2029c", "a\\u2028b\\u2029c"},
		{"bidirectional override", "a\u202eb", "a\\u202eb"},
		{"unassigned code point", "a\u0378b", "a\\u0378b"},
		{"supplementary nonprintable rune", "a\U000e0001b", "a\\U000e0001b"},
		{"invalid UTF-8", "a\xffb\xc3", "a\\xffb\\xc3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := safeText(tc.in); got != tc.want {
				t.Fatalf("safeText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestErrorAndWarningLinesEscapeControlCharacters(t *testing.T) {
	const message = "café　sample\x1b\x07\n\r\t\x00\x7f\u009b\u2028\u202e\U000e0001\xff"
	const escaped = "café　sample" + `\x1b\x07\n\r\t\x00\x7f\x9b\u2028\u202e\U000e0001\xff`
	for _, tc := range []struct {
		name, errorPrefix, warningPrefix string
		color                            bool
	}{
		{"plain", "error:", "warning:", false},
		{"color", ansiRed + "error:" + ansiReset, ansiYellow + "warning:" + ansiReset, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			a := &app{env: Env{Stderr: &stderr}, color: tc.color}
			a.errorf("detail: %s", message)
			if err := a.warnf("detail: %s", message); err != nil {
				t.Fatal(err)
			}
			a.errorf("local message")
			want := tc.errorPrefix + " detail: " + escaped + "\n" +
				tc.warningPrefix + " detail: " + escaped + "\n" +
				tc.errorPrefix + " local message\n"
			if got := stderr.String(); got != want {
				t.Fatalf("stderr = %q, want %q", got, want)
			}
		})
	}
}

func TestPrintFieldsEscapesControlCharacters(t *testing.T) {
	var buf bytes.Buffer
	a := &app{}
	m := &sandrunv1.DevSession{DevSessionId: "id", Label: "label\x1b[0m\nsecond line: sample\t한국어"}
	if err := a.printFields(&buf, m); err != nil {
		t.Fatal(err)
	}
	want := "dev_session_id: id\nlabel: label\\x1b[0m\\nsecond line: sample\\t한국어\n"
	if got := buf.String(); got != want {
		t.Fatalf("fields = %q, want %q", got, want)
	}

	buf.Reset()
	a.color = true
	fields, err := structpb.NewStruct(map[string]any{"key\x1b\n": "value\r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.printFields(&buf, fields); err != nil {
		t.Fatal(err)
	}
	want = ansiCyan + "key\\x1b\\n" + ansiReset + ": value\\r\n"
	if got := buf.String(); got != want {
		t.Fatalf("colored fields = %q, want %q", got, want)
	}
}

func TestPrintTableAlignsDisplayCells(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows [][]string
		want string
	}{
		{
			name: "ASCII",
			rows: [][]string{{"1", "AAAAAA", "owner"}, {"2", "B", "admin"}},
			want: "ID  NAME    ROLE\n1   AAAAAA  owner\n2   B       admin\n",
		},
		{
			name: "ASCII with missing cells",
			rows: [][]string{{"1", "A", "owner"}, {"2", "no role"}, {"3", "BBBBBB", "member"}},
			want: "ID  NAME  ROLE\n1   A     owner\n2   no role\n3   BBBBBB  member\n",
		},
		{
			name: "wide and combining characters",
			rows: [][]string{
				{"1", "AAAAAA", "owner"},
				{"2", "한국어", "member"},
				{"3", "漢字", "admin"},
				{"4", "ＡＢ", "member"},
				{"5", "B", "admin"},
				{"6", "cafe\u0301", "member"},
			},
			want: "ID  NAME    ROLE\n" +
				"1   AAAAAA  owner\n" +
				"2   한국어  member\n" +
				"3   漢字    admin\n" +
				"4   ＡＢ    member\n" +
				"5   B       admin\n" +
				"6   cafe\u0301    member\n",
		},
		{
			name: "emoji sequences",
			rows: [][]string{
				{"1", "AAAAAA", "owner"},
				{"2", "👍🏽", "member"},
				{"3", "漢字", "admin"},
				{"4", "✈️", "member"},
			},
			want: "ID  NAME    ROLE\n" +
				"1   AAAAAA  owner\n" +
				"2   👍🏽      member\n" +
				"3   漢字    admin\n" +
				"4   ✈️      member\n",
		},
		{
			// safeText escapes U+200D before the table measures the cell, so the
			// cell is measured as the emitted escape text: 2+6+2+6+2 = 18 cells.
			name: "zero-width joiner sequence is escaped before measuring",
			rows: [][]string{
				{"1", "AAAAAA", "owner"},
				{"2", "\U0001F468\u200d\U0001F469\u200d\U0001F467", "member"},
			},
			want: "ID  NAME                ROLE\n" +
				"1   AAAAAA              owner\n" +
				"2   \U0001F468\\u200d\U0001F469\\u200d\U0001F467  member\n",
		},
		{
			name: "decomposed Hangul",
			rows: [][]string{
				{"1", "한국어", "owner"},
				{"2", "\u1112\u1161\u11ab\u1100\u116e\u11a8\u110b\u1165", "member"},
				{"3", "\u1112\u1161", "admin"},
			},
			want: "ID  NAME    ROLE\n" +
				"1   한국어  owner\n" +
				"2   \u1112\u1161\u11ab\u1100\u116e\u11a8\u110b\u1165  member\n" +
				"3   \u1112\u1161      admin\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			a := &app{}
			if err := a.printTable(&buf, []string{"ID", "NAME", "ROLE"}, tc.rows); err != nil {
				t.Fatal(err)
			}
			if got := buf.String(); got != tc.want {
				t.Fatalf("table = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrintTableAlignsKeycaps(t *testing.T) {
	var buf bytes.Buffer
	a := &app{}
	rows := [][]string{
		{"1", "AAAAAA", "owner"},
		{"2", "1\ufe0f\u20e3", "member"},
		{"3", "ab", "admin"},
		{"4", "1", "member"},
		{"5", "#\ufe0f\u20e3", "admin"},
	}
	if err := a.printTable(&buf, []string{"ID", "NAME", "ROLE"}, rows); err != nil {
		t.Fatal(err)
	}
	want := "ID  NAME    ROLE\n" +
		"1   AAAAAA  owner\n" +
		"2   1\ufe0f\u20e3      member\n" +
		"3   ab      admin\n" +
		"4   1       member\n" +
		"5   #\ufe0f\u20e3      admin\n"
	if got := buf.String(); got != want {
		t.Fatalf("table = %q, want %q", got, want)
	}
}

// roleColumnPadding returns the number of spaces between name and the "owner"
// role value on a rendered table row. It fails unless the row is name, at least
// two ASCII spaces (the documented minimum column gap) and "owner", so a row
// that lost its name or role cannot report a matching column position.
func roleColumnPadding(line, name string) (int, error) {
	const role = "owner"
	const minGap = 2
	if !strings.HasPrefix(line, name) {
		return 0, fmt.Errorf("line %q does not start with %q", line, name)
	}
	rest := strings.TrimPrefix(line, name)
	if !strings.HasSuffix(rest, role) {
		return 0, fmt.Errorf("line %q does not end with %q after %q", line, role, name)
	}
	padding := strings.TrimSuffix(rest, role)
	if strings.Trim(padding, " ") != "" {
		return 0, fmt.Errorf("line %q is not %q, ASCII spaces and %q", line, name, role)
	}
	if len(padding) < minGap {
		return 0, fmt.Errorf("line %q has %d spaces before %q, want at least %d", line, len(padding), role, minGap)
	}
	return len(padding), nil
}

// TestRoleColumnPaddingRejectsMalformedRows is the negative control for the
// emoji alignment fixture: rows without the name or the role value, or with a
// gap below the minimum, must fail instead of reporting a column position.
func TestRoleColumnPaddingRejectsMalformedRows(t *testing.T) {
	for _, tc := range []struct {
		name    string
		line    string
		org     string
		want    int
		wantErr bool
	}{
		{"emoji row with two spaces", "Acme \u00a9\ufe0f  owner", "Acme \u00a9\ufe0f", 2, false},
		{"ASCII row with two spaces", "Acme XX  owner", "Acme XX", 2, false},
		{"wider gap", "Acme XX     owner", "Acme XX", 5, false},
		{"name and spaces only", "Acme XX    ", "Acme XX", 0, true},
		{"name only", "Acme XX", "Acme XX", 0, true},
		{"missing name", "  owner", "Acme XX", 0, true},
		{"missing name and role", "      ", "Acme XX", 0, true},
		{"zero spaces", "Acme \u00a9\ufe0fowner", "Acme \u00a9\ufe0f", 0, true},
		{"one space", "Acme XX owner", "Acme XX", 0, true},
		{"non-space padding", "Acme XX\t\towner", "Acme XX", 0, true},
		{"non-ASCII space padding", "Acme XX\u3000\u3000owner", "Acme XX", 0, true},
		{"other role", "Acme XX  admin", "Acme XX", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := roleColumnPadding(tc.line, tc.org)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("roleColumnPadding(%q, %q) = %d, want an error", tc.line, tc.org, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("roleColumnPadding(%q, %q) = %d, want %d", tc.line, tc.org, got, tc.want)
			}
		})
	}
}

// TestPrintTableAlignsEmojiFormsLikeASCII checks that an organization name with
// each emoji form pads the next column like an ASCII name of the same width.
func TestPrintTableAlignsEmojiFormsLikeASCII(t *testing.T) {
	for _, tc := range []struct {
		name  string
		org   string
		ascii string
	}{
		{"copyright with presentation selector", "Acme \u00a9\ufe0f", "Acme XX"},
		{"registered with presentation selector", "Acme \u00ae\ufe0f", "Acme XX"},
		{"bare copyright", "Acme \u00a9", "Acme X"},
		{"bare registered", "Acme \u00ae", "Acme X"},
		{"copyright with text selector", "Acme \u00a9\ufe0e", "Acme X"},
		{"registered with text selector", "Acme \u00ae\ufe0e", "Acme X"},
		{"keycap", "Acme 1\ufe0f\u20e3", "Acme XX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			a := &app{}
			rows := [][]string{{tc.org, "owner"}, {tc.ascii, "owner"}}
			if err := a.printTable(&buf, []string{"ORG", "ROLE"}, rows); err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
			if len(lines) != 3 {
				t.Fatalf("table = %q, want a header and two rows", buf.String())
			}
			orgPadding, err := roleColumnPadding(lines[1], tc.org)
			if err != nil {
				t.Fatal(err)
			}
			asciiPadding, err := roleColumnPadding(lines[2], tc.ascii)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := orgPadding, asciiPadding; got != want {
				t.Fatalf("ROLE column starts after %d spaces for %q but %d for %q in %q", got, tc.org, want, tc.ascii, buf.String())
			}
		})
	}
}

func TestPrintTableAlignsWideHeader(t *testing.T) {
	var buf bytes.Buffer
	a := &app{}
	if err := a.printTable(&buf, []string{"名前", "ROLE"}, [][]string{{"Amy", "owner"}}); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "名前  ROLE\nAmy   owner\n"; got != want {
		t.Fatalf("table = %q, want %q", got, want)
	}
}

type tableErrorWriter struct {
	writes int
	err    error
}

func (w *tableErrorWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 1 {
		return len(p), nil
	}
	return 0, w.err
}

func TestPrintTableReturnsWriteError(t *testing.T) {
	writeErr := errors.New("table write failed")
	w := &tableErrorWriter{err: writeErr}
	a := &app{}
	err := a.printTable(w, []string{"NAME", "ROLE"}, [][]string{{"漢字", "owner"}, {"Amy", "member"}})
	if err != writeErr || w.writes != 2 {
		t.Fatalf("printTable returned %v after %d writes, want %v after 2 writes", err, w.writes, writeErr)
	}
}

func TestPrintTableEscapesCells(t *testing.T) {
	var buf bytes.Buffer
	a := &app{}
	rows := [][]string{{"1", "a\nb\tc\x1b[0m", "x"}, {"2", "plain 한국어", "y"}}
	if err := a.printTable(&buf, []string{"ID", "NA\tME", "Z\xff"}, rows); err != nil {
		t.Fatal(err)
	}
	want := "ID  NA\\tME          Z\\xff\n" +
		"1   a\\nb\\tc\\x1b[0m  x\n" +
		"2   plain 한국어    y\n"
	if got := buf.String(); got != want {
		t.Fatalf("table = %q, want %q", got, want)
	}
}

func TestSessionTextOutputEscapesLabels(t *testing.T) {
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
	f.env[EnvOrganization] = f.org
	const label = "café\u202e\u2028\u2029label text"
	const escaped = "café\\u202e\\u2028\\u2029label text"
	created := f.ok("", "session", "create", "linux", "--label", label)
	if !strings.Contains(created.stdout, "\nlabel: "+escaped+"\n") {
		t.Fatalf("session create stdout = %q", created.stdout)
	}

	listed := f.ok("", "session", "list")
	if strings.Count(listed.stdout, "\n") != 2 || !strings.Contains(listed.stdout, escaped) {
		t.Fatalf("session list stdout = %q", listed.stdout)
	}
	var response sandrunv1.ListDevSessionsResponse
	listed = f.ok("", "--output", "json", "session", "list")
	if err := protojson.Unmarshal([]byte(listed.stdout), &response); err != nil {
		t.Fatal(err)
	}
	if sessions := response.GetDevSessions(); len(sessions) != 1 || sessions[0].GetLabel() != label {
		t.Fatalf("session list JSON = %q", listed.stdout)
	}
}

func TestPrintSecretPreservesRawStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	a := &app{env: Env{Stdout: &stdout, Stderr: &stderr}}
	const secret = "sample\tsecret\xff"
	if err := a.printSecret(&sandrunv1.ApiKey{Name: "sample\nname"}, "secret", secret); err != nil {
		t.Fatal(err)
	}
	if got := stdout.String(); got != secret+"\n" {
		t.Fatalf("secret stdout = %q, want %q", got, secret+"\n")
	}
	if got := stderr.String(); !strings.HasPrefix(got, "name: sample\\nname\n") {
		t.Fatalf("secret metadata stderr = %q", got)
	}
}

func TestDisplayWidth(t *testing.T) {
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
		{"precomposed Hangul", "한", 2},
		{"two-jamo syllable", "\u1112\u1161", 2},
		{"three-jamo syllable", "\u1112\u1161\u11ab", 2},
		{"syllable with trailing jamo", "한\u11a8", 2},
		{"lone vowel jamo", "\u1161", 1},
		{"lone trailing jamo", "\u11ab", 1},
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

func TestLogHandlerEscapesControlCharacters(t *testing.T) {
	for _, color := range []bool{false, true} {
		var buf bytes.Buffer
		logger := slog.New(newLogHandler(&buf, color, slog.LevelDebug))
		logger.InfoContext(context.Background(), "start\nforged", "organization_id", "a\nb\x1b[31m\xff", "k\ney", "v")
		out := buf.String()
		if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
			t.Fatalf("color=%v: want one line, got %q", color, out)
		}
		for _, want := range []string{`start\nforged`, `organization_id=a\nb\x1b[31m\xff`, `k\ney=v`} {
			if !strings.Contains(out, want) {
				t.Errorf("color=%v: missing %q in %q", color, want, out)
			}
		}
		if color != strings.Contains(out, ansiReset) {
			t.Errorf("color=%v: level color sequences changed: %q", color, out)
		}
	}
}
