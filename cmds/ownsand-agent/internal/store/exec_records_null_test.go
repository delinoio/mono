// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestLoadExecsTopLevelValue(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	for _, test := range []struct {
		name    string
		content string
		// wantErr is a part of the expected error; empty means success.
		wantErr string
		want    int
	}{
		{name: "null", content: "null", wantErr: "expected an exec record array, got null"},
		{name: "null with space", content: " \n\tnull\n", wantErr: "expected an exec record array, got null"},
		{name: "object", content: "{}\n", wantErr: "store: decode execs.json"},
		{name: "number", content: "0\n", wantErr: "store: decode execs.json"},
		{name: "string", content: "\"\"\n", wantErr: "store: decode execs.json"},
		{name: "boolean", content: "false\n", wantErr: "store: decode execs.json"},
		{name: "empty file", content: "", wantErr: "store: decode execs.json"},
		{name: "empty array", content: "[]\n"},
		{name: "populated array", content: `[{"exec_id":"a"},{"exec_id":"b"}]`, want: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(s.Path(ExecsFile), []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			var records []struct {
				ExecID string `json:"exec_id"`
			}
			err = s.LoadExecs(&records)
			switch {
			case test.wantErr == "":
				if err != nil || len(records) != test.want {
					t.Fatalf("records %+v, error %v, want %d records", records, err, test.want)
				}
			case err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), test.wantErr):
				t.Fatalf("error %v, want %q", err, test.wantErr)
			}
			got, err := os.ReadFile(s.Path(ExecsFile))
			if err != nil || !bytes.Equal(got, []byte(test.content)) {
				t.Fatalf("execs.json changed: %q, %v", got, err)
			}
		})
	}
}

func TestLoadExecsMissingFile(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var records []struct{}
	if err := s.LoadExecs(&records); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing execs.json: %v", err)
	}
}
