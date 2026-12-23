// SPDX-License-Identifier: FSL-1.1-ALv2

package vendorhttp

import (
	"bufio"
	"errors"
	"strings"
	"testing"
)

// The payload limit reads only `data:` lines, so the scanner line cap is the
// only memory bound for every other line.
func TestReadEventsLineCapWithoutData(t *testing.T) {
	for _, ending := range []struct{ name, value string }{
		{name: "LF", value: "\n"},
		{name: "CRLF", value: "\r\n"},
		{name: "CR", value: "\r"},
	} {
		for _, field := range []struct{ name, prefix string }{
			{name: "comment", prefix: ":"},
			{name: "event", prefix: "event:"},
			{name: "id", prefix: "id:"},
			{name: "unknown", prefix: "unknown:"},
		} {
			t.Run(field.name+"/"+ending.name, func(t *testing.T) {
				// The shortest rejected line, so that any higher cap fails
				// this test. With its ending, it is longer than maxEventLine.
				line := field.prefix + strings.Repeat("a", maxEventLine-len(field.prefix))
				body := line + ending.value + "data: after" + ending.value + ending.value
				err := ReadEvents(strings.NewReader(body), func(e Event) error {
					t.Errorf("unexpected event with %d data bytes", len(e.Data))
					return nil
				})
				if !errors.Is(err, bufio.ErrTooLong) {
					t.Errorf("ReadEvents returned %v, want %v", err, bufio.ErrTooLong)
				}
			})
		}
		t.Run("comment below the cap/"+ending.name, func(t *testing.T) {
			line := ":" + strings.Repeat("a", maxEventLine-len(":")-1)
			body := line + ending.value + "data: after" + ending.value + ending.value
			var got []string
			err := ReadEvents(strings.NewReader(body), func(e Event) error {
				got = append(got, string(e.Data))
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0] != "after" {
				t.Errorf("want only the following event, got %d events", len(got))
			}
		})
	}
}
