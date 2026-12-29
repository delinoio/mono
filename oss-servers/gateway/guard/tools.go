// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

func text(obj map[string]any, field string) string {
	value, _ := obj[field].(string)
	return value
}

// tool checks one tool against every policy. Aliases are further spellings of
// the same name and type, so that a policy entry in any spelling applies.
func (g *inspector) tool(name, kind string, aliases ...string) error {
	names := append([]string{name}, aliases...)
	return g.checkTool(names, append([]string{kind}, aliases...), names, nil)
}

// checkTool takes the canonical name and type first. A provider can also
// normalize policy entries that differ from the spellings in the payload.
// Content rules inspect only the supplied content names.
func (g *inspector) checkTool(names, kinds, contentNames []string, canonical func(string) string) error {
	if !identifier.MatchString(names[0]) || !identifier.MatchString(kinds[0]) {
		return ErrPayload
	}
	for _, spelling := range contentNames {
		if _, err := g.filter(spelling, true); err != nil {
			return err
		}
	}
	listed := func(list, spellings []string) bool {
		return slices.ContainsFunc(list, func(v string) bool {
			return slices.Contains(spellings, v) || canonical != nil && canonical(v) == spellings[0]
		})
	}
	for _, p := range g.policies {
		var rule string
		switch {
		case listed(p.DenyNames, names):
			rule = "tool.deny_name"
		case listed(p.DenyTypes, kinds):
			rule = "tool.deny_type"
		case p.AllowNames != nil && !listed(p.AllowNames, names):
			rule = "tool.allow_name"
		case p.AllowTypes != nil && !listed(p.AllowTypes, kinds):
			rule = "tool.allow_type"
		default:
			continue
		}
		g.record(Event{Rule: rule, Tool: names[0], Outcome: "blocked"})
		return ErrBlocked
	}
	return nil
}

func (g *inspector) geminiTool(field string) error {
	names := geminiToolSpellings(field)
	return g.checkTool(names, names, names, nil)
}

// Gemini accepts the lowerCamelCase and original snake_case spelling of a
// field. Both spellings name one tool, reported in lowerCamelCase.
func geminiToolSpellings(field string) []string {
	var camel, snake strings.Builder
	upper := false
	for _, r := range field {
		if r == '_' {
			upper = true
			continue
		}
		if upper {
			r = unicode.ToUpper(r)
			upper = false
		}
		camel.WriteRune(r)
		if unicode.IsUpper(r) {
			snake.WriteByte('_')
		}
		snake.WriteRune(unicode.ToLower(r))
	}
	return []string{camel.String(), snake.String()}
}

func (g *inspector) geminiToolCall(value any) error {
	call, ok := value.(map[string]any)
	if !ok {
		return ErrPayload
	}
	toolType, hasCamel := call["toolType"]
	snakeType, hasSnake := call["tool_type"]
	if hasCamel && hasSnake {
		return ErrPayload
	}
	if hasSnake {
		toolType = snakeType
	}
	kind, _ := toolType.(string)
	var field string
	switch kind {
	case "GOOGLE_SEARCH_WEB", "GOOGLE_SEARCH_IMAGE":
		field = "googleSearch"
	case "URL_CONTEXT":
		field = "urlContext"
	case "GOOGLE_MAPS":
		field = "googleMaps"
	case "FILE_SEARCH":
		field = "fileSearch"
	case "MEDIA_PROCESSING":
		field = "mediaProcessing"
	default:
		return ErrPayload
	}
	names := geminiToolSpellings(field)
	// The wire enum identifies the tool when a client replays this part.
	return g.checkTool(names, names, []string{kind}, nil)
}

var anthropicToolVersion = regexp.MustCompile(`^(web_search|web_fetch|code_execution|tool_search_tool_regex|tool_search_tool_bm25)_[0-9]{8}$`)

func anthropicToolIdentity(spelling string) string {
	switch spelling {
	case "bash_code_execution", "text_editor_code_execution":
		return "code_execution"
	}
	if match := anthropicToolVersion.FindStringSubmatch(spelling); match != nil {
		return match[1]
	}
	return spelling
}

var openAIWebSearchVersion = regexp.MustCompile(`^web_search(_preview)?_[0-9]{4}_[0-9]{2}_[0-9]{2}$`)

// openAIToolIdentity returns the call identity for supported OpenAI built-in
// tool types and selectors. An empty result leaves other types alone.
func openAIToolIdentity(spelling string) string {
	switch spelling {
	case "web_search", "web_search_preview":
		return "web_search"
	case "computer", "computer_use", "computer_use_preview":
		return "computer"
	}
	if openAIWebSearchVersion.MatchString(spelling) {
		return "web_search"
	}
	return ""
}

func (g *inspector) builtinTool(identity, name string, canonical func(string) string) error {
	if !identifier.MatchString(name) {
		return ErrPayload
	}
	return g.checkTool([]string{identity}, []string{identity}, []string{name}, canonical)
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
			if err := g.geminiTool(key); err != nil {
				return err
			}
		}
		return nil
	}
	if name == "" && kind != "function" && kind != "custom" {
		name = kind
	}
	if match := anthropicToolVersion.FindStringSubmatch(kind); match != nil {
		return g.builtinTool(match[1], name, anthropicToolIdentity)
	}
	if kind == "tool_search_tool_regex" || kind == "tool_search_tool_bm25" {
		return g.builtinTool(kind, name, anthropicToolIdentity)
	}
	if identity := openAIToolIdentity(kind); identity != "" {
		return g.builtinTool(identity, name, openAIToolIdentity)
	}
	return g.tool(name, kind)
}

func (g *inspector) checkTools(obj map[string]any) error {
	kind := text(obj, "type")
	switch kind {
	case "function_call", "tool_use":
		if err := g.tool(text(obj, "name"), "function"); err != nil {
			return err
		}
	case "server_tool_use":
		name := text(obj, "name")
		if err := g.builtinTool(anthropicToolIdentity(name), name, anthropicToolIdentity); err != nil {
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
		if err := g.geminiTool("codeExecution"); err != nil {
			return err
		}
	default:
		if strings.HasSuffix(kind, "_call") {
			typ := strings.TrimSuffix(kind, "_call")
			name := text(obj, "name")
			if name == "" {
				name = typ
			}
			if identity := openAIToolIdentity(typ); identity != "" {
				if err := g.builtinTool(identity, name, openAIToolIdentity); err != nil {
					return err
				}
			} else if err := g.tool(name, typ); err != nil {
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
				case "allowed_tools":
					// Responses carries the list directly. Chat Completions
					// nests it under allowed_tools. The envelope walk checks
					// the entries in both shapes.
					choice := tool
					if nested, ok := tool["allowed_tools"].(map[string]any); ok {
						choice = nested
					}
					if _, ok := choice["tools"].([]any); !ok {
						return ErrPayload
					}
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
		case "toolCall", "tool_call":
			if err := g.geminiToolCall(value); err != nil {
				return err
			}
		case "executableCode", "executable_code":
			if err := g.geminiTool("codeExecution"); err != nil {
				return err
			}
		case "web_search_options":
			// Chat Completions enables the web search of the provider with this
			// option instead of a tool list entry, even when it is empty. It
			// has the same identity as the web_search built-in tool.
			if err := g.builtinTool("web_search", "web_search", openAIToolIdentity); err != nil {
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
