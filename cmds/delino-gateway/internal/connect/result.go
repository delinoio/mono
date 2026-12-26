// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"encoding/json"
	"strings"
	"time"
)

// Status is the outcome for one account.
type Status string

const (
	// Connected means that the provider accepted the key.
	Connected Status = "connected"
	// Unverified means that the gateway saved the key, and nothing shows yet
	// that the provider accepts it.
	Unverified Status = "unverified"
	// Rejected means that the gateway saved the key and the provider refused it.
	Rejected Status = "rejected"
	// Failed means that the gateway saved nothing, or that the outcome is unknown.
	// Only an unknown outcome has the step StepRetry.
	Failed Status = "failed"
)

// EnumValues lists the statuses.
func (Status) EnumValues() []string {
	return []string{string(Connected), string(Unverified), string(Rejected), string(Failed)}
}

// Evidence names the reason for a status.
type Evidence string

const (
	BySignIn      Evidence = "provider_sign_in"
	ByUsageReport Evidence = "usage_report"
	ByModelList   Evidence = "model_list"
	ByTestRequest Evidence = "test_request"
	Unchecked     Evidence = "none"
)

// EnumValues lists the kinds of evidence.
func (Evidence) EnumValues() []string {
	return []string{string(BySignIn), string(ByUsageReport), string(ByModelList), string(ByTestRequest), string(Unchecked)}
}

// StepCode identifies something that is missing.
type StepCode string

const (
	StepRetry        StepCode = "retry"
	StepReconnect    StepCode = "reconnect"
	StepVerify       StepCode = "verify"
	StepRoute        StepCode = "route_alias"
	StepModels       StepCode = "add_models"
	StepPrices       StepCode = "set_prices"
	StepReviewPrices StepCode = "review_prices"
	StepPlan         StepCode = "describe_plan"
	StepCleanUp      StepCode = "clean_up"
)

// EnumValues lists the steps.
func (StepCode) EnumValues() []string {
	return []string{string(StepRetry), string(StepReconnect), string(StepVerify), string(StepRoute), string(StepModels), string(StepPrices), string(StepReviewPrices), string(StepPlan), string(StepCleanUp)}
}

// Step tells a person or an agent what to do next.
type Step struct {
	Code    StepCode
	Text    string
	Command string `json:",omitempty"`
	// Tool names the MCP tool for the step. Only the MCP server sets it.
	Tool string `json:",omitempty"`
}

// Result is the final status of one account. It never contains a key.
type Result struct {
	Name      string
	Service   string `json:",omitempty"`
	Pool      string `json:",omitempty"`
	Status    Status
	CheckedBy Evidence
	// Replaced is true when an account with this name got a new key.
	Replaced  bool     `json:",omitempty"`
	Providers []string `json:",omitempty"`
	// Overview is null when the account was not saved or is not readable.
	Overview  *Overview `json:",omitempty"`
	Error     *Problem  `json:",omitempty"`
	NextSteps []Step

	at      time.Time
	service Service
}

// Failure describes a failed account to the person.
func (r Result) Failure() string {
	if r.Error.Refused() {
		return "The gateway saved nothing. " + r.Error.Error()
	}
	return "It is not known whether the gateway saved the key. List the accounts before you try again. " + r.Error.Error()
}

func (r *Result) step(code StepCode, text, command string) {
	r.NextSteps = append(r.NextSteps, Step{Code: code, Text: text, Command: command})
}

// Commands writes the commands of a next step for the selected server.
type Commands struct {
	Cloud          bool
	URL, Workspace string
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (c Commands) target() string {
	out := ""
	if c.URL != "" {
		out += " --url " + quote(c.URL)
	}
	if c.Workspace != "" {
		out += " --workspace " + quote(c.Workspace)
	}
	return out
}

func (c Commands) account(args ...string) string {
	out := "delino-gateway account " + strings.Join(args, " ")
	if c.Cloud {
		out += " --cloud"
	}
	return out + c.target()
}

// rpc returns a pipeline, because a provider can name a model with any text.
func (c Commands) rpc(action string, input any) string {
	command := "delino-gateway "
	if c.Cloud {
		command += "cloud "
	}
	command += "rpc " + action
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return ""
		}
		command = "printf '%s\\n' " + quote(string(raw)) + " | " + command + " --input -"
	}
	return command + c.target()
}
