// SPDX-License-Identifier: Apache-2.0

package codex

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/proto"
)

// turn converts the messages of one active turn. The read loop calls it, so
// its fields need no lock, except withdraw.
type turn struct {
	client               *client
	sink                 agent.Sink
	completed            chan turnResult
	allowPersistentRules bool
	// thread is the thread of the turn. A subagent has another thread.
	thread string

	// streamed has the text IDs that arrived in parts.
	streamed map[string]struct{}
	// calls has the last state of each tool call of the thread.
	calls map[string]*byoav1.ToolCall
	// subagentCalls has the last state of each file-change item of a subagent,
	// by thread and item ID.
	subagentCalls map[threadItem]*byoav1.ToolCall

	mu sync.Mutex
	// withdraw closes the open permission requests by JSON-RPC ID.
	withdraw map[string]func()
}

type turnResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Info json.RawMessage `json:"codexErrorInfo"`
	} `json:"error"`
}

// code returns the name of the error. Codex sends a string or an object with
// one key.
func (r turnResult) code() string {
	if r.Error == nil {
		return ""
	}
	var name string
	if json.Unmarshal(r.Error.Info, &name) == nil {
		return name
	}
	var detailed map[string]json.RawMessage
	if json.Unmarshal(r.Error.Info, &detailed) == nil {
		for key := range detailed {
			return key
		}
	}
	return ""
}

// threadItem identifies an item of a thread.
type threadItem struct {
	thread string
	id     string
}

func newTurn(c *client, sink agent.Sink, threadID string, allowPersistentRules bool) *turn {
	return &turn{
		client: c, sink: sink, completed: make(chan turnResult, 16), thread: threadID,
		allowPersistentRules: allowPersistentRules,
		streamed:             map[string]struct{}{}, calls: map[string]*byoav1.ToolCall{},
		subagentCalls: map[threadItem]*byoav1.ToolCall{}, withdraw: map[string]func(){},
	}
}

// item has the fields of all item types that the driver reports.
type item struct {
	Type    string   `json:"type"`
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Summary []string `json:"summary"`
	Status  string   `json:"status"`

	Command          string          `json:"command"`
	CommandActions   []commandAction `json:"commandActions"`
	AggregatedOutput string          `json:"aggregatedOutput"`

	Changes []change `json:"changes"`

	Server string          `json:"server"`
	Tool   string          `json:"tool"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`

	Query string `json:"query"`
	Path  string `json:"path"`
}

type commandAction struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

type change struct {
	Path string `json:"path"`
	Kind struct {
		Type string `json:"type"`
	} `json:"kind"`
	Diff string `json:"diff"`
}

func (t *turn) notification(message agent.Incoming) {
	switch message.Method {
	case "item/agentMessage/delta", "item/reasoning/summaryTextDelta":
		var delta struct {
			ItemID       string `json:"itemId"`
			Delta        string `json:"delta"`
			SummaryIndex int    `json:"summaryIndex"`
		}
		if json.Unmarshal(message.Params, &delta) != nil {
			return
		}
		t.streamed[delta.ItemID] = struct{}{}
		if message.Method == "item/agentMessage/delta" {
			t.sink.Message(delta.ItemID, delta.Delta)
		} else {
			t.sink.Reasoning(delta.ItemID+"#"+strconv.Itoa(delta.SummaryIndex), delta.Delta)
		}
	case "item/started", "item/completed":
		var params struct {
			Item item `json:"item"`
		}
		if json.Unmarshal(message.Params, &params) == nil {
			t.item(params.Item, message.Method == "item/completed")
		}
	case "serverRequest/resolved":
		var params struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(message.Params, &params) == nil {
			t.mu.Lock()
			withdraw := t.withdraw[string(params.RequestID)]
			delete(t.withdraw, string(params.RequestID))
			t.mu.Unlock()
			if withdraw != nil {
				withdraw()
			}
		}
	case "turn/completed":
		var params struct {
			Turn turnResult `json:"turn"`
		}
		if json.Unmarshal(message.Params, &params) != nil {
			params.Turn.Status = "failed"
		}
		select {
		case t.completed <- params.Turn:
		default:
		}
	}
}

func (t *turn) item(value item, completed bool) {
	switch value.Type {
	case "agentMessage":
		if _, streamed := t.streamed[value.ID]; completed && !streamed {
			t.sink.Message(value.ID, value.Text)
		}
		return
	case "reasoning":
		if _, streamed := t.streamed[value.ID]; completed && !streamed {
			for i, text := range value.Summary {
				t.sink.Reasoning(value.ID+"#"+strconv.Itoa(i), text)
			}
		}
		return
	}
	call := callOf(value, completed)
	if call == nil {
		return
	}
	t.calls[value.ID] = call
	t.sink.ToolCall(call)
}

// subagentItem records a file-change item of a subagent thread for the
// approval request that this turn receives. The item is not a run event.
func (t *turn) subagentItem(threadID string, message agent.Incoming) {
	var params struct {
		Item item `json:"item"`
	}
	if json.Unmarshal(message.Params, &params) != nil || params.Item.Type != "fileChange" {
		return
	}
	call := callOf(params.Item, message.Method == "item/completed")
	if call == nil {
		return
	}
	t.subagentCalls[threadItem{thread: threadID, id: params.Item.ID}] = call
}

// callOf converts an item to a tool call with its state.
func callOf(value item, completed bool) *byoav1.ToolCall {
	call := toolCall(value)
	if call == nil {
		return nil
	}
	call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS
	if completed {
		call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED
		if value.Status == "failed" || value.Status == "declined" {
			call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_FAILED
		}
	}
	return call
}

// toolCall converts an item, or returns nil for an item that is not a tool
// call.
func toolCall(value item) *byoav1.ToolCall {
	call := &byoav1.ToolCall{ToolCallId: value.ID, Kind: byoav1.ToolKind_TOOL_KIND_OTHER}
	switch value.Type {
	case "commandExecution":
		fillCommand(call, value.Command, value.CommandActions)
		call.Output = value.AggregatedOutput
	case "fileChange":
		call.Kind = byoav1.ToolKind_TOOL_KIND_EDIT
		for _, change := range value.Changes {
			call.Paths = append(call.Paths, change.Path)
			diff := change.Diff
			// Codex sends the content of the file for a new or deleted file.
			switch change.Kind.Type {
			case "add":
				diff = agent.AddedFileDiff(diff)
			case "delete":
				diff = agent.DeletedFileDiff(diff)
			}
			call.Diffs = append(call.Diffs, &byoav1.FileDiff{Path: change.Path, UnifiedDiff: diff})
		}
		call.Title = strings.Join(call.Paths, ", ")
	case "mcpToolCall":
		call.Title = value.Server + ": " + value.Tool
		call.Output = resultText(value.Result)
		if value.Error != nil {
			call.Output = value.Error.Message
		}
	case "dynamicToolCall", "collabAgentToolCall":
		call.Title = value.Tool
	case "webSearch":
		call.Kind = byoav1.ToolKind_TOOL_KIND_FETCH
		call.Title = value.Query
	case "imageView":
		call.Kind = byoav1.ToolKind_TOOL_KIND_READ
		call.Title = value.Path
		call.Paths = []string{value.Path}
	default:
		return nil
	}
	return call
}

func resultText(result json.RawMessage) string {
	var value struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if len(result) == 0 || json.Unmarshal(result, &value) != nil {
		return ""
	}
	texts := make([]string, 0, len(value.Content))
	for _, content := range value.Content {
		if content.Text != "" {
			texts = append(texts, content.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// fillCommand sets the command and what it does.
func fillCommand(call *byoav1.ToolCall, command string, actions []commandAction) {
	call.Kind = byoav1.ToolKind_TOOL_KIND_EXECUTE
	call.Command = displayCommand(command)
	call.Title = call.Command
	only := func(kinds ...string) bool {
		return len(actions) > 0 && !slices.ContainsFunc(actions, func(action commandAction) bool {
			return !slices.Contains(kinds, action.Type)
		})
	}
	switch {
	case only("read"):
		call.Kind = byoav1.ToolKind_TOOL_KIND_READ
	case only("read", "search", "listFiles"):
		call.Kind = byoav1.ToolKind_TOOL_KIND_SEARCH
	}
	call.Paths = nil
	for _, action := range actions {
		if action.Type != "unknown" && action.Path != "" {
			call.Paths = append(call.Paths, action.Path)
		}
	}
}

// choice is a permission option with the decision that Codex expects.
type choice struct {
	option   *byoav1.PermissionOption
	decision any
}

func newChoice(id, label string, kind byoav1.PermissionOptionKind, decision any) choice {
	return choice{option: &byoav1.PermissionOption{OptionId: id, Label: label, Kind: kind}, decision: decision}
}

const (
	allowOnce   = byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE
	allowAlways = byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS
	rejectOnce  = byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE
)

// request answers a request of Codex or forwards it to the user. threadID is
// the thread that sent the request.
func (t *turn) request(message agent.Incoming, threadID string) {
	var params struct {
		ItemID             string            `json:"itemId"`
		Reason             string            `json:"reason"`
		Command            string            `json:"command"`
		CommandActions     []commandAction   `json:"commandActions"`
		AvailableDecisions []json.RawMessage `json:"availableDecisions"`
		Permissions        json.RawMessage   `json:"permissions"`
	}
	if json.Unmarshal(message.Params, &params) != nil {
		t.client.ReplyError(message.ID, agent.RPCInvalidParams, "invalid params")
		return
	}
	call := &byoav1.ToolCall{}
	var known *byoav1.ToolCall
	if threadID == t.thread {
		known = t.calls[params.ItemID]
	} else {
		known = t.subagentCalls[threadItem{thread: threadID, id: params.ItemID}]
	}
	if known != nil {
		// The sink keeps the reported value, so do not change it.
		call = proto.Clone(known).(*byoav1.ToolCall)
	} else {
		call = &byoav1.ToolCall{ToolCallId: params.ItemID, Kind: byoav1.ToolKind_TOOL_KIND_OTHER}
	}
	switch message.Method {
	case "item/commandExecution/requestApproval":
		if params.Command != "" {
			// A terminal input request reuses the ID of the command that opened
			// the terminal, but the user is deciding on this request's command.
			fillCommand(call, params.Command, params.CommandActions)
			call.Kind = byoav1.ToolKind_TOOL_KIND_EXECUTE
		}
		t.ask(message.ID, call, params.Reason, commandChoices(params.AvailableDecisions, t.allowPersistentRules), func(decision any) any {
			return map[string]any{"decision": decision}
		})
	case "item/fileChange/requestApproval":
		call.Kind = byoav1.ToolKind_TOOL_KIND_EDIT
		if call.GetTitle() == "" {
			call.Title = "Edit files (byoa cannot show the changes)"
		}
		t.ask(message.ID, call, params.Reason, []choice{
			newChoice("accept", "Allow once", allowOnce, "accept"),
			newChoice("acceptForSession", "Always allow in this session", allowAlways, "acceptForSession"),
			newChoice("decline", "Reject", rejectOnce, "decline"),
		}, func(decision any) any { return map[string]any{"decision": decision} })
	case "item/permissions/requestApproval":
		nothing := map[string]any{"permissions": map[string]any{}, "scope": "turn"}
		access := describePermissions(params.Permissions)
		const maximumAccessDescription = 32 << 10
		if len(access) > maximumAccessDescription {
			t.client.Reply(message.ID, nothing)
			return
		}
		if call.GetTitle() == "" {
			call.Title = "Use additional permissions"
		}
		// Put the bounded access list first so it fits when Execution
		// shortens the reason to 64 KiB.
		reason := "Requested access: " + access
		if params.Reason != "" {
			reason += "\n\n" + params.Reason
		}
		t.ask(message.ID, call, reason, []choice{
			newChoice("turn", "Allow once", allowOnce, map[string]any{"permissions": params.Permissions, "scope": "turn"}),
			newChoice("session", "Always allow in this session", allowAlways, map[string]any{"permissions": params.Permissions, "scope": "session"}),
			newChoice("decline", "Reject", rejectOnce, nothing),
		}, func(decision any) any { return decision })
	case "mcpServer/elicitation/request":
		// The protocol has no message for a form.
		t.client.Reply(message.ID, map[string]any{"action": "decline", "content": nil, "_meta": nil})
	case "item/tool/requestUserInput":
		t.client.Reply(message.ID, map[string]any{"answers": map[string]any{}})
	default:
		t.client.ReplyError(message.ID, agent.RPCMethodNotFound, "byoa does not support this request")
	}
}

// describePermissions lists the requested access. An unknown format is shown as
// it is.
func describePermissions(raw json.RawMessage) string {
	var profile struct {
		Network *struct {
			Enabled bool `json:"enabled"`
		} `json:"network"`
		FileSystem *struct {
			Read    []string `json:"read"`
			Write   []string `json:"write"`
			Entries []struct {
				Access string `json:"access"`
				Path   struct {
					Type    string          `json:"type"`
					Path    string          `json:"path"`
					Pattern string          `json:"pattern"`
					Value   json.RawMessage `json:"value"`
				} `json:"path"`
			} `json:"entries"`
		} `json:"fileSystem"`
	}
	if json.Unmarshal(raw, &profile) != nil {
		return string(raw)
	}
	var lines []string
	add := func(line string) {
		// Codex repeats the paths of `read` and `write` in `entries`.
		if !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if profile.Network != nil && profile.Network.Enabled {
		add("network")
	}
	if files := profile.FileSystem; files != nil {
		for _, path := range files.Read {
			add("read " + path)
		}
		for _, path := range files.Write {
			add("write " + path)
		}
		for _, entry := range files.Entries {
			path := entry.Path.Path
			switch entry.Path.Type {
			case "glob_pattern":
				path = entry.Path.Pattern
			case "special":
				path = string(entry.Path.Value)
			}
			add(entry.Access + " " + path)
		}
	}
	if len(lines) == 0 {
		return string(raw)
	}
	return strings.Join(lines, ", ")
}

// commandChoices returns the options for a command. Codex names the decisions
// that it accepts. An older version does not, and accepts the standard ones.
func commandChoices(available []json.RawMessage, allowPersistentRules bool) []choice {
	standard := []choice{
		newChoice("accept", "Allow once", allowOnce, "accept"),
		newChoice("acceptForSession", "Always allow in this session", allowAlways, "acceptForSession"),
		newChoice("decline", "Reject", rejectOnce, "decline"),
	}
	if len(available) == 0 {
		return standard
	}
	var result []choice
	canReject := false
	for i, raw := range available {
		var name string
		if json.Unmarshal(raw, &name) == nil {
			for _, candidate := range standard {
				if candidate.decision == name {
					result = append(result, candidate)
					canReject = canReject || name == "decline"
				}
			}
			continue
		}
		if !allowPersistentRules {
			continue
		}
		var amendment struct {
			Rule *struct {
				Prefix []string `json:"execpolicy_amendment"`
			} `json:"acceptWithExecpolicyAmendment"`
		}
		if json.Unmarshal(raw, &amendment) == nil && amendment.Rule != nil && len(amendment.Rule.Prefix) > 0 {
			label := ruleLabel(amendment.Rule.Prefix)
			if len(label) <= agent.MaximumPermissionOptionLabel {
				result = append(result, newChoice("rule-"+strconv.Itoa(i), label, allowAlways, raw))
			}
		}
	}
	if !canReject {
		// "cancel" rejects the command and ends the turn.
		result = append(result, newChoice("cancel", "Reject and stop", rejectOnce, "cancel"))
	}
	return result
}

// ruleLabel describes a rule that permits all commands with a prefix.
func ruleLabel(prefix []string) string {
	args := make([]string, len(prefix))
	for i, arg := range prefix {
		// Quote arguments that need delimiters so the prefix shows each argument's boundaries.
		if arg == "" || strings.ContainsAny(arg, `'"\`) || strings.ContainsFunc(arg, unicode.IsSpace) {
			arg = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		}
		args[i] = arg
	}
	return "Allow permanently for all Codex sessions and projects, also with extra arguments: commands that start with " +
		strconv.Quote(strings.Join(args, " "))
}

// rejectionDecision returns the decision for a request that closes without a user
// answer. It prefers a reject choice, so that an unanswered request never
// allows the action or carries an execpolicy amendment. "decline" wins when
// Codex offers it; otherwise the last reject choice is kept, which is "cancel"
// for a command that offers no "decline".
func rejectionDecision(choices []choice) any {
	var fallback any
	for _, choice := range choices {
		if choice.option.GetKind() != rejectOnce {
			continue
		}
		if decision, ok := choice.decision.(string); ok && decision == "decline" {
			return decision
		}
		fallback = choice.decision
	}
	if fallback != nil {
		return fallback
	}
	return choices[len(choices)-1].decision
}

func (t *turn) ask(id json.RawMessage, call *byoav1.ToolCall, reason string, choices []choice, response func(any) any) {
	request := &byoav1.PermissionRequest{ToolCall: call, Reason: reason}
	decisions := map[string]any{}
	// Without an answer, reject the action.
	rejection := rejectionDecision(choices)
	for _, choice := range choices {
		request.Options = append(request.Options, choice.option)
		decisions[choice.option.GetOptionId()] = choice.decision
	}
	key := string(id)
	withdraw := t.sink.Permission(request, func(optionID string) {
		t.mu.Lock()
		delete(t.withdraw, key)
		t.mu.Unlock()
		decision, found := decisions[optionID]
		if !found {
			decision = rejection
		}
		t.client.Reply(id, response(decision))
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	t.withdraw[key] = withdraw
}
