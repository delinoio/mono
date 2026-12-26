// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"slices"
	"strings"
)

func text(obj map[string]any, field string) string {
	value, _ := obj[field].(string)
	return value
}

func (g *inspector) tool(name, kind string) error {
	if !identifier.MatchString(name) || !identifier.MatchString(kind) {
		return ErrPayload
	}
	if _, err := g.filter(name, true); err != nil {
		return err
	}
	for _, p := range g.policies {
		var rule string
		switch {
		case slices.Contains(p.DenyNames, name):
			rule = "tool.deny_name"
		case slices.Contains(p.DenyTypes, kind):
			rule = "tool.deny_type"
		case p.AllowNames != nil && !slices.Contains(p.AllowNames, name):
			rule = "tool.allow_name"
		case p.AllowTypes != nil && !slices.Contains(p.AllowTypes, kind):
			rule = "tool.allow_type"
		default:
			continue
		}
		g.record(Event{Rule: rule, Tool: name, Outcome: "blocked"})
		return ErrBlocked
	}
	return nil
}

func (g *inspector) definition(obj map[string]any) error {
	kind, name := text(obj, "type"), text(obj, "name")
	if fn, ok := obj["function"].(map[string]any); ok {
		if kind != "" && kind != "function" {
			return ErrPayload
		}
		return g.tool(text(fn, "name"), "function")
	}
	if kind == "" {
		if name != "" {
			return g.tool(name, "function")
		}
		// Gemini represents built-ins as object keys, and custom functions as
		// arrays of declarations. Inspect every entry of a mixed tool.
		if len(obj) == 0 {
			return ErrPayload
		}
		for key := range obj {
			if key == "functionDeclarations" || key == "function_declarations" {
				continue
			}
			if err := g.tool(key, key); err != nil {
				return err
			}
		}
		return nil
	}
	if name == "" && kind != "function" && kind != "custom" {
		name = kind
	}
	return g.tool(name, kind)
}

func (g *inspector) checkTools(obj map[string]any) error {
	kind := text(obj, "type")
	switch kind {
	case "function_call", "tool_use", "server_tool_use":
		if err := g.tool(text(obj, "name"), "function"); err != nil {
			return err
		}
	case "custom_tool_call":
		if err := g.tool(text(obj, "name"), "custom"); err != nil {
			return err
		}
	case "mcp_tool_use":
		// Anthropic reports MCP connector calls with this type. They have the
		// tool type of the Responses mcp_call item.
		if err := g.tool(text(obj, "name"), "mcp"); err != nil {
			return err
		}
	case "executable_code":
		if err := g.tool("codeExecution", "codeExecution"); err != nil {
			return err
		}
	default:
		if strings.HasSuffix(kind, "_call") {
			typ := strings.TrimSuffix(kind, "_call")
			name := text(obj, "name")
			if name == "" {
				name = typ
			}
			if err := g.tool(name, typ); err != nil {
				return err
			}
		}
	}
	for key, value := range obj {
		if value == nil {
			continue
		}
		switch key {
		case "tools", "tool_calls", "functions", "functionDeclarations", "function_declarations":
			list, ok := value.([]any)
			if !ok {
				return ErrPayload
			}
			for _, entry := range list {
				tool, ok := entry.(map[string]any)
				if !ok {
					return ErrPayload
				}
				if err := g.definition(tool); err != nil {
					return err
				}
			}
		case "functionCall", "function_call", "tool_choice":
			if s, ok := value.(string); ok && (s == "auto" || s == "none" || s == "required") {
				continue
			}
			tool, ok := value.(map[string]any)
			if !ok {
				return ErrPayload
			}
			if key == "tool_choice" {
				switch text(tool, "type") {
				case "auto", "any", "none":
					continue
				case "tool":
					if err := g.tool(text(tool, "name"), "function"); err != nil {
						return err
					}
					continue
				}
			}
			if err := g.definition(tool); err != nil {
				return err
			}
		case "executableCode":
			if err := g.tool("codeExecution", "codeExecution"); err != nil {
				return err
			}
		}
	}
	return nil
}

func toolEnvelope(parent map[string]any, key string) bool {
	switch key {
	case "input":
		return parent["type"] != "tool_use" && parent["type"] != "server_tool_use" && parent["type"] != "mcp_tool_use"
	case "output":
		return parent["type"] != "function_call_output" && parent["type"] != "custom_tool_call_output"
	case "content":
		return parent["type"] != "tool_result" && parent["role"] != "tool"
	case "tools", "messages", "message", "choices", "delta", "response", "item",
		"content_block", "candidates", "contents", "parts", "system", "instructions",
		"session", "conversation", "tool_choice", "allowed_tools", "generateContentRequest":
		return true
	}
	return false
}
