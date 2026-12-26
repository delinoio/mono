// SPDX-License-Identifier: FSL-1.1-ALv2

// Package sje encodes and validates one turn of a sandboxed SandFlow workflow.
// The service never executes the generated program on the host.
package sje

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"unicode/utf8"
)

type Step struct {
	Ordinal int             `json:"ordinal"`
	Kind    string          `json:"kind"`
	Name    string          `json:"name"`
	Payload json.RawMessage `json:"payload"`
	Retries int             `json:"retries"`
	Group   string          `json:"group"`
	Parent  int             `json:"parent"`
}

type Record struct {
	// Delay continuations until all sibling operations have been replayed.
	MoreInBatch bool            `json:"moreInBatch,omitempty"`
	Step        Step            `json:"step"`
	Result      json.RawMessage `json:"result"`
	Failed      bool            `json:"failed"`
	Pending     bool            `json:"pending"`
}

type Request struct {
	Source  string          `json:"source"`
	Input   json.RawMessage `json:"input"`
	History []Record        `json:"history"`
}

type Result struct {
	Steps  []Step          `json:"steps"`
	Done   bool            `json:"done"`
	Output json.RawMessage `json:"output"`
}

//go:embed runtime.ts
var runtime string

// The SDK accepts one async default export. SJE parses the complete module,
// including parameter annotations, type parameters and nested functions.
var entry = regexp.MustCompile(`^(?:(?:\s+|//[^\n]*\n|/\*(?s:.*?)\*/))*export\s+default\s+(async\b)`)

// Program supplies only the input and replay outcomes to the guest. Keep all
// expected operations in the service to check the journal independently.
func Program(req Request) ([]byte, error) {
	match := entry.FindStringSubmatchIndex(req.Source)
	if match == nil || !utf8.ValidString(req.Source) {
		return nil, errors.New("expected a TypeScript async default export")
	}
	type outcome struct {
		MoreInBatch bool            `json:"moreInBatch,omitempty"`
		Result      json.RawMessage `json:"result"`
		Failed      bool            `json:"failed"`
		Pending     bool            `json:"pending"`
	}
	outcomes := make([]outcome, len(req.History))
	for i, r := range req.History {
		if r.Step.Ordinal != i+1 {
			return nil, errors.New("invalid replay history")
		}
		outcomes[i] = outcome{r.MoreInBatch, r.Result, r.Failed, r.Pending}
	}
	data, err := json.Marshal(struct {
		Input   json.RawMessage `json:"input"`
		History []outcome       `json:"history"`
	}{req.Input, outcomes})
	if err != nil {
		return nil, errors.New("invalid workflow input or replay result")
	}
	// JSON.parse keeps "__proto__" an ordinary data key. Double encoding
	// also keeps control characters and arbitrary results out of source.
	quoted, err := json.Marshal(string(data))
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("const __sandflowData = JSON.parse(")
	b.Write(quoted)
	b.WriteString(");\n")
	b.WriteString(runtime)
	b.WriteString("\nconst __sandflowWorkflow = ")
	b.WriteString(req.Source[match[2]:])
	b.WriteString("\n;__sandflowRun(__sandflowWorkflow);\n")
	return b.Bytes(), nil
}

// Decode checks the whole journal before returning any new work. A single
// invalid line invalidates the turn, including any preceding instructions.
func Decode(req Request, stdout []byte) (Result, error) {
	if len(stdout) > 4<<20 || !utf8.Valid(stdout) {
		return Result{}, errors.New("invalid or oversized SJE output")
	}
	var result Result
	var seen int
	for line := range bytes.Lines(stdout) {
		data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("sandflow:"))
		if !ok || result.Done {
			return Result{}, errors.New("unexpected SJE output")
		}
		var msg struct {
			Step   *Step           `json:"step"`
			Output json.RawMessage `json:"output"`
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if !json.Valid(data) || dec.Decode(&msg) != nil || (msg.Step == nil) == (msg.Output == nil) {
			return Result{}, errors.New("invalid SJE journal entry")
		}
		if msg.Step == nil {
			result.Done = true
			result.Output = msg.Output
			continue
		}
		seen++
		step := *msg.Step
		if step.Ordinal != seen {
			return Result{}, errors.New("invalid SJE operation ordinal")
		}
		if err := Validate(step); err != nil {
			return Result{}, err
		}
		if seen <= len(req.History) {
			expected, err := json.Marshal(req.History[seen-1].Step)
			got, encodeErr := json.Marshal(step)
			if err != nil || encodeErr != nil || !bytes.Equal(expected, got) {
				return Result{}, fmt.Errorf("workflow replay diverged at operation %d", seen)
			}
			continue
		}
		if len(result.Steps) >= 128 || seen > 1024 {
			return Result{}, errors.New("workflow operation limit reached")
		}
		result.Steps = append(result.Steps, step)
	}
	if seen < len(req.History) {
		return Result{}, errors.New("workflow skipped a recorded operation")
	}
	if result.Done && len(result.Steps) != 0 {
		return Result{}, errors.New("workflow returned before awaiting its operations")
	}
	if !result.Done && len(result.Steps) == 0 {
		return Result{}, errors.New("workflow stopped without new operations or a result")
	}
	return result, nil
}
