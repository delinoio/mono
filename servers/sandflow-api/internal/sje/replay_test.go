// SPDX-License-Identifier: FSL-1.1-ALv2

package sje

import (
	"encoding/json"
	"strings"
	"testing"
)

const stepLine = `sandflow:{"step":{"ordinal":1,"kind":"command","name":"Check","payload":{"command":["ls"]},"retries":1}}` + "\n"
const outputLine = `sandflow:{"output":false}` + "\n"

func TestReplayJournal(t *testing.T) {
	r, err := Decode(Request{}, []byte(stepLine))
	if err != nil || r.Done || len(r.Steps) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	req := Request{History: []Record{{Step: r.Steps[0]}}}
	r, err = Decode(req, []byte(stepLine+outputLine))
	if err != nil || !r.Done || string(r.Output) != "false" || len(r.Steps) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []string{
		"", stepLine, outputLine, stepLine + stepLine,
		strings.Replace(stepLine, "ls", "date", 1) + outputLine,
		strings.Replace(stepLine, "Check", "Other", 1) + outputLine,
		strings.Replace(stepLine, "retries\":1", "retries\":0", 1) + outputLine,
		stepLine + outputLine + outputLine, stepLine + "failed", stepLine + `sandflow:{"output":0,"unknown":5}`,
	} {
		if r, err = Decode(req, []byte(bad)); err == nil || len(r.Steps) != 0 || r.Done {
			t.Fatalf("accepted %s", bad)
		}
	}
	if _, err := Decode(Request{}, []byte(stepLine+outputLine)); err == nil {
		t.Fatal("returned before waiting")
	}
}

func TestLimits(t *testing.T) {
	for _, tt := range []struct {
		kind, payload string
		valid         bool
	}{
		{"agent", `{"prompt":"help"}`, true},
		{"approval", `{"prompt":" "}`, false},
		{"event", `{"event":"ready"}`, true},
		{"command", `{"command":["echo",""]}`, true},
		{"command", `{"command":["echo",null]}`, false},
		{"command", `{"command":["echo","\u0000"]}`, false},
		{"command", `{"command":["echo"],"actor":"other"}`, false},
		{"sleep", `{"ms":1}`, true},
		{"sleep", `{"ms":1.5}`, false},
		{"sleep", `{"ms":null}`, false},
		{"sleep", `{"ms":31536000001}`, false},
		{"manager", `{"prompt":"plan"}`, false},
	} {
		step := Step{Ordinal: 1, Kind: tt.kind, Name: "step", Payload: json.RawMessage(tt.payload)}
		if (Validate(step) == nil) != tt.valid {
			t.Errorf("unexpected validation for %s %s", tt.kind, tt.payload)
		}
	}
	if _, err := Program(Request{Source: "export const workflow = 5"}); err == nil {
		t.Fatal("accepted invalid default export")
	}
}
