// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// logRecordIntField reports whether the JSON log record line carries key as a
// JSON number equal to want. A substring match is not enough: `"parts":2` is a
// prefix of `"parts":20`. A string value ("2"), a fractional number (2.5), a
// missing key and a line that is not a JSON object do not match.
func logRecordIntField(line, key string, want int64) bool {
	decoder := json.NewDecoder(strings.NewReader(line))
	decoder.UseNumber()
	var record map[string]any
	if err := decoder.Decode(&record); err != nil {
		return false
	}
	number, ok := record[key].(json.Number)
	if !ok {
		return false
	}
	got, err := strconv.ParseInt(number.String(), 10, 64)
	return err == nil && got == want
}

// wantLogIntField checks that every event record carries key as the JSON number
// want. It does not count the records; pair it with wantLogCount.
func (f *exportVerifyFixture) wantLogIntField(t *testing.T, event, key string, want int64) {
	t.Helper()
	for line := range strings.SplitSeq(f.env.Logs.String(), "\n") {
		if !strings.Contains(line, `"msg":"`+event+`"`) {
			continue
		}
		if !logRecordIntField(line, key, want) {
			t.Errorf("%s event lacks %s as the number %d: %s", event, key, want, line)
		}
	}
}

func TestLogRecordIntField(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		line string
		want bool
	}{
		{name: "numeric match", line: `{"level":"INFO","msg":"export_verified","parts":2}`, want: true},
		{name: "numeric match in the middle", line: `{"parts":2,"msg":"export_verified"}`, want: true},
		{name: "longer number with the wanted prefix", line: `{"msg":"export_verified","parts":20}`},
		{name: "string value", line: `{"msg":"export_verified","parts":"2"}`},
		{name: "fractional value", line: `{"msg":"export_verified","parts":2.5}`},
		{name: "missing field", line: `{"msg":"export_verified"}`},
		{name: "key only in another value", line: `{"msg":"export_verified","note":"\"parts\":2"}`},
		{name: "not JSON", line: `export_verified "parts":2`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := logRecordIntField(tc.line, "parts", 2); got != tc.want {
				t.Fatalf("logRecordIntField(%s, parts, 2) = %v, want %v", tc.line, got, tc.want)
			}
		})
	}
}
