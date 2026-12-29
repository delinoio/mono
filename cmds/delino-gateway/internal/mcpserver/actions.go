// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// actionInfo is the answer of action.describe.
type actionInfo struct {
	Name, Grant, Description string
	InputSchema              json.RawMessage `json:",omitempty"`
	Example                  json.RawMessage `json:",omitempty"`
	ReadOnly, Destructive    bool
	SecretFields             []string `json:",omitempty"`
	SecretResults            []string `json:",omitempty"`
	Available                bool
}

type actionView struct {
	Name, Description string
	// Level is the --allow level that run_action needs. It is empty when
	// run_action refuses the action.
	Level Level `json:",omitempty"`
	// Refused explains why run_action does not run the action.
	Refused       string   `json:",omitempty"`
	NeedsApproval bool     `json:",omitempty"`
	InputSchema   any      `json:",omitempty"`
	Example       any      `json:",omitempty"`
	SecretFields  []string `json:",omitempty"`
	SecretResults []string `json:",omitempty"`
}

type describeInput struct {
	Action string `json:"action,omitempty" jsonschema:"name such as alias.set. Without it, the tool lists all actions"`
}

type describeOutput struct{ Actions []actionView }

type runInput struct {
	Action       string         `json:"action"`
	Input        map[string]any `json:"input,omitempty" jsonschema:"input object as in describe_action"`
	Confirmation string         `json:"confirmation,omitempty" jsonschema:"Confirmation of the preview, after the person agreed"`
}

type actionResult struct {
	JSON      string
	Truncated bool   `json:",omitempty"`
	Note      string `json:",omitempty"`
}

// reversible lists the writing actions of the level configure. Every other
// action that writes needs manage, also one that a later version adds.
var reversible = []string{"alias.set", "pool.set", "model.set", "model.resolve", "model.sync", "monitor.configure", "billing.set", "cache.invalidate", "policy.set", "config.apply", "config.rollback"}

// confirmed lists the reversible actions that can grant access, replace much or
// make something public.
var confirmed = []string{"policy.set", "config.apply", "config.rollback", "monitor.configure"}

func (a actionInfo) level() Level {
	switch {
	case a.ReadOnly:
		return Read
	case slices.Contains(reversible, a.Name):
		return Configure
	}
	return Manage
}

func (a actionInfo) approval() bool {
	return !a.ReadOnly && (a.level() == Manage || a.Destructive || slices.Contains(confirmed, a.Name))
}

// replacedBy reads the settings that an action replaces completely, for the
// approval and for the check of the present state.
var replacedBy = map[string]func(context.Context, *Server, map[string]any) (json.RawMessage, error){
	"monitor.configure": func(ctx context.Context, s *Server, _ map[string]any) (json.RawMessage, error) {
		var answer struct{ Config json.RawMessage }
		err := s.cfg.Call(ctx, "monitor.get", none{}, &answer)
		return answer.Config, err
	},
	"provider.set": func(ctx context.Context, s *Server, input map[string]any) (json.RawMessage, error) {
		// provider.list also has the health, which changes with every request.
		var document struct{ Providers map[string]json.RawMessage }
		if err := s.cfg.Call(ctx, "config.get", none{}, &document); err != nil {
			return nil, err
		}
		for field, value := range input {
			// The gateway accepts a field name in any letter case.
			if name, ok := value.(string); ok && strings.EqualFold(field, "Name") {
				return document.Providers[name], nil
			}
		}
		return nil, nil
	},
}

// refusal explains why run_action never runs an action.
func (a actionInfo) refusal() string {
	switch {
	case !a.Available:
		return "This gateway does not support the action."
	case a.Grant == "public":
		return "This action signs a person in. The person must use the command line."
	case a.Name == "account.connect":
		return "Use connect_account, so that the key does not pass through the conversation."
	case a.Name == "key.issue":
		return "Use issue_client_key. For another client, the person can run delino-gateway rpc key.issue."
	case a.Name == "config.apply":
		return "Use apply_config."
	case a.Name == "policy.set":
		return "Use set_policy, which shows the policy that it replaces."
	case slices.Contains([]string{"playground", "backup.create", "backup.restore"}, a.Name):
		return "The input needs a secret. The person must use the command line."
	}
	return ""
}

func (a actionInfo) view(details bool) actionView {
	v := actionView{Name: a.Name, Description: a.Description, Refused: a.refusal(), NeedsApproval: a.approval()}
	if v.Refused == "" {
		v.Level = a.level()
	}
	if details {
		v.SecretFields, v.SecretResults = a.SecretFields, a.SecretResults
		_ = json.Unmarshal(a.InputSchema, &v.InputSchema)
		_ = json.Unmarshal(a.Example, &v.Example)
	}
	return v
}

func (s *Server) action(ctx context.Context, name string) (actionInfo, error) {
	var out actionInfo
	if name == "" {
		return out, errors.New("action is empty. Call describe_action to list the actions")
	}
	err := s.cfg.Call(ctx, "action.describe", map[string]string{"Action": name}, &out)
	return out, err
}

func (s *Server) registerActions() {
	read(s, tool{name: "describe_action", title: "Describe action", description: "List the management actions, or show the input schema and an example of one. Use it with run_action only when no other tool fits."},
		func(ctx context.Context, in describeInput) (describeOutput, error) {
			if in.Action != "" {
				info, err := s.action(ctx, in.Action)
				return describeOutput{[]actionView{info.view(true)}}, err
			}
			var all []actionInfo
			if err := s.cfg.Call(ctx, "action.describe", none{}, &all); err != nil {
				return describeOutput{}, err
			}
			out := describeOutput{Actions: []actionView{}}
			for _, a := range all {
				out.Actions = append(out.Actions, a.view(false))
			}
			return out, nil
		})
	run := tool{"run_action", "Run action", "Run one management action that no other tool covers. The level of this server limits the actions. Inputs with a secret are refused, and a secret in a result is masked. Actions that delete, replace or grant something need the approval of the person.", destroys, true}
	if s.cfg.Level == Read {
		run.effect, run.open = reads, false
		run.description = "Run one read-only management action that no other tool covers. A secret in a result is masked."
	}
	add(s, run, s.runAction)
}

// secretInput finds a secret in the input. The gateway accepts field names in
// any letter case.
func secretInput(input map[string]any, fields []string) string {
	for name, value := range input {
		if value == nil || value == "" {
			continue
		}
		if slices.ContainsFunc(fields, func(f string) bool { return strings.EqualFold(f, name) }) {
			return name
		}
	}
	return ""
}

func (s *Server) runAction(ctx context.Context, req *mcp.CallToolRequest, in runInput) (*mcp.CallToolResult, gated[actionResult], error) {
	var out gated[actionResult]
	seen := make(map[string]string, len(in.Input))
	// Sort the original names so the diagnostic always names the same pair.
	for _, field := range slices.Sorted(maps.Keys(in.Input)) {
		// The smallest rune in each simple-fold cycle gives the same
		// equivalence as strings.EqualFold.
		folded := strings.Map(func(r rune) rune {
			for {
				next := unicode.SimpleFold(r)
				if next <= r {
					return next
				}
				r = next
			}
		}, field)
		if other, ok := seen[folded]; ok {
			return nil, out, fmt.Errorf("input fields %q and %q match ignoring case", other, field)
		}
		seen[folded] = field
	}
	if in.Input == nil {
		in.Input = map[string]any{}
	}
	info, err := s.action(ctx, in.Action)
	if err != nil {
		return nil, out, err
	}
	if text := info.refusal(); text != "" {
		return nil, out, errors.New(text)
	}
	if level := info.level(); !s.cfg.Level.includes(level) {
		return nil, out, errors.New("this action needs a server with --allow " + string(level) + ". This server has " + string(s.cfg.Level) + ". The person can also run delino-gateway rpc " + info.Name)
	}
	if name := secretInput(in.Input, info.SecretFields); name != "" {
		return nil, out, errors.New("the field " + name + " carries a secret, and no secret may pass through this conversation. Use connect_account or reconnect_account for a provider key. Treat the value that you sent as disclosed, and ask the person to replace it")
	}
	if info.approval() {
		raw, err := json.Marshal(in.Input)
		if err != nil {
			return nil, out, err
		}
		p := preview{Summary: "Run " + info.Name + " on the gateway?", Details: []string{info.Description, "Input: " + string(raw)}}
		if len(info.SecretResults) > 0 {
			p.Details = append(p.Details, "The new secret will not be shown here and cannot be read later. If somebody needs it, run delino-gateway rpc "+info.Name+" in a terminal instead.")
		}
		var state any
		if info.Name == "config.rollback" {
			// The gateway binds its preview to the present configuration.
			var answer struct {
				Confirmation string
				Changes      []documentChange
			}
			// With a confirmation, the call would already make the change. The
			// gateway accepts a field name in any letter case.
			for name := range in.Input {
				if strings.EqualFold(name, "Confirmation") {
					delete(in.Input, name)
				}
			}
			if err := s.cfg.Call(ctx, info.Name, in.Input, &answer); err != nil {
				return nil, out, err
			}
			state = answer.Confirmation
			if changesProviders(answer.Changes) && !s.cfg.Level.includes(Manage) {
				return nil, out, errors.New("this version changes a provider, and a provider receives keys. Start the server with --allow manage")
			}
			for i, c := range answer.Changes {
				if i < 40 {
					p.Details = append(p.Details, c.Operation+" "+c.Path)
				}
			}
			p.Details = append(p.Details, strconv.Itoa(len(answer.Changes))+" changes in total")
		}
		if source, ok := replacedBy[info.Name]; ok {
			present, err := source(ctx, s, in.Input)
			if err != nil {
				return nil, out, err
			}
			p.Details = append(p.Details, "Current settings: "+cmp.Or(string(present), "none"))
			state = present
		}
		confirmation := in.Confirmation
		in.Confirmation = ""
		res, pending, ok, err := approve[actionResult](ctx, s, req, in, state, confirmation, p)
		if err != nil || !ok {
			return res, pending, err
		}
		if stamp, isText := state.(string); isText {
			in.Input["Confirmation"] = stamp
		}
	}
	var raw json.RawMessage
	if err := s.cfg.Call(ctx, info.Name, in.Input, &raw); err != nil {
		return nil, out, err
	}
	masked, found := redact(raw, info.SecretResults)
	result := actionResult{JSON: string(masked)}
	if found {
		result.Note = "A secret in the result is masked. It cannot be read later."
	}
	if len(result.JSON) > maxText {
		result.JSON, result.Truncated = strings.ToValidUTF8(result.JSON[:maxText], ""), true
		result.Note = strings.TrimSpace(result.Note + " The result was cut, so it is not valid JSON. Use a filter of the action or another tool.")
	}
	out.Status, out.Result = statusDone, &result
	return nil, out, nil
}

// redact masks the named fields at any depth.
func redact(raw json.RawMessage, fields []string) (json.RawMessage, bool) {
	if len(fields) == 0 {
		return raw, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return json.RawMessage(`"The result could not be checked for secrets."`), true
	}
	found := false
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for name, item := range v {
				if item != nil && item != "" && slices.ContainsFunc(fields, func(f string) bool { return strings.EqualFold(f, name) }) {
					v[name], found = "********", true
					continue
				}
				walk(item)
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(value)
	out, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("null"), true
	}
	return out, found
}

type clientKeyInput struct {
	Client       string `json:"client" jsonschema:"claude-code, codex or opencode"`
	Model        string `json:"model" jsonschema:"alias that the client uses for all work"`
	Context      int    `json:"context_tokens,omitempty" jsonschema:"context window of the alias"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"Confirmation of the preview, after the person agreed"`
}

type clientKeyResult struct {
	Setup any `jsonschema:"changed file and settings, and the ID of the key. The key itself is only in a private file"`
}

func (s *Server) registerManage() {
	s.registerAccountsManage()
	add(s, tool{"issue_client_key", "Issue client key", "Point Claude Code, Codex or OpenCode on this computer at an alias of the gateway. Issues a virtual key and stores it in a private file that only the client reads. The key is not returned. Needs the approval of the person, because it changes the model configuration of the client.", destroys, false},
		func(ctx context.Context, req *mcp.CallToolRequest, in clientKeyInput) (*mcp.CallToolResult, gated[clientKeyResult], error) {
			key := ClientKey{in.Client, in.Model, in.Context}
			planned, err := s.cfg.SetUp(ctx, key, true)
			if err != nil {
				return nil, gated[clientKeyResult]{}, err
			}
			raw, err := json.Marshal(planned)
			if err != nil {
				return nil, gated[clientKeyResult]{}, err
			}
			p := preview{"Issue a virtual key and change the configuration of " + in.Client + " on this computer?", []string{"All of the client's work then uses the alias " + cmp.Or(in.Model, "?") + ".", "Planned changes: " + string(raw)}}
			confirmation := in.Confirmation
			in.Confirmation = ""
			res, out, ok, err := approve[clientKeyResult](ctx, s, req, in, json.RawMessage(raw), confirmation, p)
			if err != nil || !ok {
				return res, out, err
			}
			done, err := s.cfg.SetUp(ctx, key, false)
			if err != nil {
				return nil, out, err
			}
			out.Status, out.Result = statusDone, &clientKeyResult{done}
			return nil, out, nil
		})
}
