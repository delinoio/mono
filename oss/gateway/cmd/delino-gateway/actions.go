// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
)

func (e *rpcFailure) attrs() []any {
	attrs := []any{"code", e.code, "request_id", e.requestID}
	for _, item := range [][2]string{{"message", e.message}, {"field", e.field}, {"hint", e.hint}} {
		if item[1] != "" {
			attrs = append(attrs, item[0], item[1])
		}
	}
	return attrs
}

// actions prints the inputs of one action, or one line for each action. With
// --json it prints the complete result of action.describe.
func (o options) actions(ctx context.Context, out io.Writer) error {
	input := []byte("{}")
	if len(o.args) == 2 {
		input, _ = json.Marshal(map[string]string{"Action": o.args[1]})
	}
	if o.json {
		return o.execute(ctx, out, "action.describe", input)
	}
	o.json = true
	var result bytes.Buffer
	if err := o.execute(ctx, &result, "action.describe", input); err != nil {
		return err
	}
	if len(o.args) == 2 {
		return printAction(out, result.Bytes())
	}
	var list []struct {
		Name, Grant, Description string
		Available                bool
	}
	if json.Unmarshal(result.Bytes(), &list) != nil {
		return errors.New("invalid action list. Check the gateway version")
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "ACTION\tPERMISSION\tDESCRIPTION")
	for _, action := range list {
		description := escaped(action.Description)
		if !action.Available {
			description = "[not available here] " + description
		}
		fmt.Fprintf(table, "%s\t%s\t%s\n", escaped(action.Name), escaped(action.Grant), description)
	}
	return table.Flush()
}

func printAction(out io.Writer, data []byte) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return errors.New("invalid action description. Check the gateway version")
	}
	documents := []struct{ name, title string }{{"Example", "Example input"}, {"InputSchema", "Input schema"}}
	rest := map[string]json.RawMessage{}
	for name, value := range fields {
		if name != documents[0].name && name != documents[1].name {
			rest[name] = value
		}
	}
	raw, _ := json.Marshal(rest)
	if err := displayRecord(out, raw); err != nil {
		return err
	}
	for _, document := range documents {
		// Encoding escapes the control characters of a string.
		text, err := json.MarshalIndent(fields[document.name], "", "  ")
		if err != nil {
			return errors.New("invalid action description. Check the gateway version")
		}
		if _, err := fmt.Fprintf(out, "%s:\n%s\n", document.title, text); err != nil {
			return err
		}
	}
	return nil
}
