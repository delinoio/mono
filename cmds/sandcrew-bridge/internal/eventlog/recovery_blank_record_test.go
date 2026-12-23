// SPDX-License-Identifier: Apache-2.0

package eventlog

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRecoveryWarnsForWhitespaceOnlyRecords(t *testing.T) {
	t.Parallel()

	const before = "{\"sequence\":\"1\",\"inputAccepted\":{\"inputId\":\"before\"}}\n"
	const blank = " \t\r\n"
	const after = "{\"sequence\":\"3\",\"inputRejected\":{\"inputId\":\"after\"}}\n"

	tests := []struct {
		name    string
		content string
		// parseWarnings holds the line-end offset of each expected parse
		// warning.
		parseWarnings []int
		partialLine   bool
		sequence      uint64
		inputs        []string
	}{
		{
			name:          "whitespace record between events",
			content:       before + blank + after,
			parseWarnings: []int{len(before + blank)},
			sequence:      3,
			inputs:        []string{"before", "after"},
		},
		{
			name:          "bare newline records",
			content:       "\n" + before + "\n",
			parseWarnings: []int{1, len("\n" + before + "\n")},
			sequence:      1,
			inputs:        []string{"before"},
		},
		{name: "empty log"},
		{name: "valid lines", content: before + after, sequence: 3, inputs: []string{"before", "after"}},
		{name: "unterminated whitespace", content: before + " \t", partialLine: true, sequence: 1, inputs: []string{"before"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "events.jsonl")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			log, err := Open(path, Options{Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
			if err != nil {
				t.Fatal(err)
			}
			closeLog := closeOnCleanup(t, log)

			var parseWarnings []int
			partialLine := false
			for line := range strings.Lines(logs.String()) {
				var record map[string]any
				if err := json.Unmarshal([]byte(line), &record); err != nil {
					t.Fatalf("log record %q: %v", line, err)
				}
				switch record[slog.MessageKey] {
				case "event log line does not parse":
					offset, ok := record["log_end_offset"].(float64)
					// Time, level, message and offset only: no line contents
					// and no decoder error text.
					if len(record) != 4 || record[slog.LevelKey] != "WARN" || !ok {
						t.Fatalf("parse warning %q", line)
					}
					parseWarnings = append(parseWarnings, int(offset))
				case "event log ends with a partial line":
					partialLine = true
				default:
					t.Fatalf("unexpected log record %q", line)
				}
			}
			if !slices.Equal(parseWarnings, test.parseWarnings) {
				t.Fatalf("parse warning offsets %v, want %v", parseWarnings, test.parseWarnings)
			}
			if partialLine != test.partialLine {
				t.Fatalf("partial line warning %v, want %v", partialLine, test.partialLine)
			}
			if got := log.LastSequence(); got != test.sequence {
				t.Fatalf("LastSequence() = %d, want %d", got, test.sequence)
			}
			for _, id := range test.inputs {
				if !log.HasInput(id) {
					t.Fatalf("input %q is not remembered", id)
				}
			}

			if err := log.Append(accepted("next")); err != nil {
				t.Fatal(err)
			}
			if err := closeLog(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			last, err := Decode([]byte(lines[len(lines)-1]))
			if err != nil {
				t.Fatal(err)
			}
			if last.GetSequence() != test.sequence+1 || last.GetLogEndOffset() != uint64(len(data)) {
				t.Fatalf("appended event %v, log size %d", last, len(data))
			}
		})
	}
}
