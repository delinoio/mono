// SPDX-License-Identifier: Apache-2.0

package sandapi

import (
	"encoding/json"
	"errors"
	"strings"

	pb "github.com/delinoio/mono/protos/delino/sandflow/v1"
)

type Program struct {
	Name      string `json:"name"`
	Source    string `json:"source" jsonschema:"inline TypeScript source, including sand.* or crew.* operations"`
	Input     string `json:"input_json,omitempty"`
	Vendor    string `json:"default_vendor,omitempty" jsonschema:"claude-code or openai-codex"`
	Profile   string `json:"runner_profile_id,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

func ValidJSON(value string) bool { return len(value) <= 64<<10 && json.Valid([]byte(value)) }

func FlowVendor(name string) pb.Vendor { return Enum[pb.Vendor](pb.Vendor_value, "VENDOR_", name) }

func (p Program) Request(org string) (*pb.SubmitProgramRequest, error) {
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Source) == "" {
		return nil, errors.New("program name and TypeScript source are required")
	}
	if p.Input != "" && !ValidJSON(p.Input) {
		return nil, errors.New("expected JSON input of at most 64 KiB")
	}
	m := &pb.SubmitProgramRequest{OrganizationId: org, Name: p.Name, Source: p.Source, InputJson: p.Input}
	if p.Vendor != "" {
		v := FlowVendor(p.Vendor)
		if v == 0 {
			return nil, errors.New("invalid vendor")
		}
		m.DefaultVendor = &v
	}
	if p.Profile != "" {
		m.RunnerProfileId = &p.Profile
	}
	var err error
	m.RequestId, err = RequestID(p.RequestID)
	return m, err
}

type Event struct {
	RunID string `json:"run_id"`
	Name  string `json:"event_name"`
	Step  string `json:"step_id,omitempty"`
	Value string `json:"value_json"`
}

func (e Event) Request() (*pb.SendEventRequest, error) {
	if e.RunID == "" || strings.TrimSpace(e.Name) == "" || !ValidJSON(e.Value) {
		return nil, errors.New("provide a run, event name and JSON value of at most 64 KiB")
	}
	m := &pb.SendEventRequest{RunId: e.RunID, EventName: e.Name, ValueJson: e.Value}
	if e.Step != "" {
		m.StepId = &e.Step
	}
	return m, nil
}

type Intervention struct {
	RunID  string `json:"run_id"`
	Action string `json:"action" jsonschema:"retry, approve, reject, event, resolve or cancel"`
	Step   string `json:"step_id,omitempty"`
	Value  string `json:"value_json,omitempty"`
}

func (i Intervention) Request() (*pb.InterveneRequest, error) {
	action := Enum[pb.Action](pb.Action_value, "ACTION_", i.Action)
	if i.RunID == "" || action == 0 || action != pb.Action_ACTION_CANCEL && i.Step == "" {
		return nil, errors.New("provide a run, a valid action and a step ID unless cancelling")
	}
	if (i.Value != "" || action == pb.Action_ACTION_RESOLVE || action == pb.Action_ACTION_EVENT) && !ValidJSON(i.Value) {
		return nil, errors.New("expected a JSON value of at most 64 KiB")
	}
	return &pb.InterveneRequest{RunId: i.RunID, Action: action, StepId: i.Step, ValueJson: i.Value}, nil
}
