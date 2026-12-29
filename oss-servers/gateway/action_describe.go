// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// actionInfo is the public description of one management action.
type actionInfo struct {
	Name, Grant, Description string
	InputSchema              map[string]any
	Example                  json.RawMessage
	ReadOnly, Destructive    bool
	SecretFields             []string
	SecretResults            []string
	Available                bool
}

func (d actionDoc) object() schema.Object {
	if d.Input == nil {
		d.Input = struct{}{}
	}
	return schema.Object{Type: reflect.TypeOf(d.Input), Fields: d.Fields, Required: d.Required}
}

func (d actionDoc) schema() map[string]any {
	out := inputNotes.JSON(d.object())
	out["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	properties := out["properties"].(map[string]any)
	for _, name := range d.Secrets {
		properties[name].(map[string]any)["writeOnly"] = true
	}
	for name, help := range d.Help {
		properties[name].(map[string]any)["description"] = help
	}
	if d.Document != nil {
		document := properties["YAML"].(map[string]any)
		document["contentMediaType"] = "application/yaml"
		document["contentSchema"] = inputNotes.JSON(schema.Object{Type: reflect.TypeOf(d.Document)})
	}
	return out
}

func checkActionInput(action string, raw json.RawMessage, cause error) error {
	located := inputNotes.Check(raw, actionDocs[action].object(), cause)
	if action != "monitor.configure" || located == nil {
		return located
	}
	var problem *schema.Error
	if !errors.As(located, &problem) || !strings.HasPrefix(problem.Message, "This value must be one of:") {
		return located
	}
	parts := strings.Split(problem.Field, "/")
	if len(parts) != 4 || parts[1] != "Rules" || parts[3] != "Metric" {
		return located
	}
	index, err := strconv.Atoi(parts[2])
	if err != nil {
		return located
	}
	kind, ok := monitorRuleKind(raw, index)
	if !ok {
		return schema.New(cause, problem.Field, "This metric is not valid for this rule kind.", "")
	}
	switch kind {
	case monitor.Anomaly:
		return schema.New(cause, problem.Field, "The metric of an anomaly rule must be requests, tokens, cost or error_rate.", "")
	case monitor.PoolCapacity:
		return schema.New(cause, problem.Field, "The metric of a pool rule must be unavailable or depletion.", "")
	default:
		if !slices.Contains(kind.EnumValues(), string(kind)) {
			return schema.New(cause, problem.Field, "This metric is not valid for this rule kind.", "")
		}
		return located
	}
}

func monitorRuleKind(raw json.RawMessage, index int) (monitor.Kind, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return "", false
	}
	var rulesRaw json.RawMessage
	foundRules := false
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return "", false
		}
		name, ok := token.(string)
		if !ok {
			return "", false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return "", false
		}
		if strings.EqualFold(name, "Rules") {
			if foundRules {
				return "", false
			}
			foundRules = true
			rulesRaw = value
		}
	}
	if !foundRules {
		return "", false
	}
	var rules []json.RawMessage
	if json.Unmarshal(rulesRaw, &rules) != nil || index < 0 || index >= len(rules) {
		return "", false
	}
	ruleDecoder := json.NewDecoder(bytes.NewReader(rules[index]))
	if token, err := ruleDecoder.Token(); err != nil || token != json.Delim('{') {
		return "", false
	}
	var kind monitor.Kind
	foundKind := false
	for ruleDecoder.More() {
		token, err := ruleDecoder.Token()
		if err != nil {
			return "", false
		}
		name, ok := token.(string)
		if !ok {
			return "", false
		}
		var value json.RawMessage
		if ruleDecoder.Decode(&value) != nil {
			return "", false
		}
		if strings.EqualFold(name, "Kind") {
			if foundKind || json.Unmarshal(value, &kind) != nil {
				return "", false
			}
			foundKind = true
		}
	}
	return kind, foundKind
}

func (g *gateway) describe(raw json.RawMessage) (any, error) {
	var in describeInput
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	if in.Action == "" {
		out := []actionInfo{}
		for _, name := range slices.Sorted(maps.Keys(actionDocs)) {
			out = append(out, g.actionInfo(name))
		}
		return out, nil
	}
	if _, ok := actionDocs[in.Action]; !ok {
		return nil, invalid("/Action", "This action does not exist.", similarAction(in.Action))
	}
	return g.actionInfo(in.Action), nil
}

func (g *gateway) actionInfo(name string) actionInfo {
	d := actionDocs[name]
	return actionInfo{
		Name: name, Grant: strings.ToLower(strings.TrimPrefix(commands[name].String(), "GRANT_")), Description: d.Description,
		InputSchema: d.schema(), Example: json.RawMessage(cmp.Or(d.Example, "{}")),
		ReadOnly: d.ReadOnly, Destructive: d.Destructive,
		SecretFields: append([]string{}, d.Secrets...), SecretResults: append([]string{}, d.Discloses...),
		Available: g.available(name),
	}
}

// available reports whether this deployment supports the action. The rights of
// the caller do not change the result.
func (g *gateway) available(action string) bool {
	switch {
	case g.approved != nil:
		return managedAction(action)
	case strings.HasPrefix(action, "oidc."):
		return g.oidc != nil
	case strings.HasPrefix(action, "hybrid."):
		return g.cloud != nil
	}
	return g.cloud == nil || !hybridManaged(action)
}

// hybridManaged lists the actions that Gateway Cloud replaces in an
// installation with Hybrid.
func hybridManaged(action string) bool {
	switch action {
	case "provider.set", "provider.delete", "alias.set", "alias.delete", "pool.set", "pool.delete", "account.connect", "policy.set", "config.apply", "config.rollback", "backup.restore":
		return true
	}
	return false
}

var errNoWorkspace = schema.New(errDenied, "", "This action needs a workspace.", "Set workspace in the request. Call identity.list to find the workspace ID.")

func similarAction(name string) string {
	hint := "Call action.describe without Action to list all actions."
	if closest := schema.Closest(name, slices.Sorted(maps.Keys(actionDocs))); closest != "" {
		hint = "Did you mean " + closest + "? " + hint
	}
	return hint
}

func unknownActionError(cause error, action string) error {
	if action == "" {
		return schema.New(cause, "", "Set exactly one of action and operation.", similarAction(""))
	}
	return schema.New(cause, "", "This action does not exist.", similarAction(action))
}

func describeHint(action string) string {
	return `Call action.describe with {"Action":"` + action + `"} to see the input schema and an example.`
}

// explain adds the location of an input problem to a refusal by a handler.
// Call it only after the grant checks. It reads the input and the registry and
// never the state, so it keeps the code and cannot disclose an object.
func explain(action string, raw json.RawMessage, err error) error {
	if err == nil {
		return nil
	}
	_, name, _ := failureCode(err)
	refused := name == "permission_denied"
	if name != "invalid_input" && !refused {
		return err
	}
	var problem *schema.Error
	if !errors.As(err, &problem) {
		located := checkActionInput(action, raw, err)
		switch {
		case located != nil:
		case refused:
			return err
		case errors.Is(err, config.ErrBackup):
			located = schema.New(err, "", "The archive, its password or its source workspace is not valid here.", "")
		case errors.Is(err, hybrid.ErrReplay):
			located = schema.New(err, "/ID", "No held event has this ID.", "Call hybrid.status to see the held events.")
		default:
			located = schema.New(err, "", "The input does not fit the current state.", "")
		}
		errors.As(located, &problem)
	}
	if problem.Hint == "" {
		return schema.New(err, problem.Field, problem.Message, describeHint(action))
	}
	return schema.New(err, problem.Field, problem.Message, problem.Hint)
}
