// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type approvalStatus string

const (
	statusDone     approvalStatus = "done"
	statusConfirm  approvalStatus = "confirmation_required"
	statusDeclined approvalStatus = "declined"
	statusChanged  approvalStatus = "state_changed"
)

func (approvalStatus) EnumValues() []string {
	return []string{string(statusDone), string(statusConfirm), string(statusDeclined), string(statusChanged)}
}

// preview is what the person decides about.
type preview struct {
	Summary string
	Details []string `json:",omitempty"`
}

func (p preview) text() string {
	text := p.Summary
	for _, d := range p.Details {
		text += "\n- " + d
	}
	return text
}

// gated is the result of a tool that needs an approval.
type gated[T any] struct {
	Status approvalStatus
	// Preview, Confirmation and Instructions are set only for
	// confirmation_required.
	Preview      *preview `json:",omitempty"`
	Confirmation string   `json:",omitempty"`
	Instructions string   `json:",omitempty"`
	Result       *T       `json:",omitempty"`
}

const (
	approvalName = "approval"
	// maxQuestion bounds what a person can read in one question. Never shorten
	// it, because the hidden part could be the one that matters.
	maxQuestion     = 16_000
	approvalTimeout = 10 * time.Minute
	maxApprovals    = 256
)

// approvals remembers what the person was asked. An entry is valid once, for a
// short time and only for the same call on the same state.
type approvals struct {
	mu   sync.Mutex
	open map[string]approval
	now  func() time.Time
}

type approval struct {
	subject string
	asked   bool // The client asked the person. A tool argument must not use it.
	ends    time.Time
}

func (a *approvals) add(subject string, asked bool) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.open == nil {
		a.open = map[string]approval{}
	}
	now := a.now()
	for id, entry := range a.open {
		if !now.Before(entry.ends) || len(a.open) >= maxApprovals {
			delete(a.open, id)
		}
	}
	id := rand.Text()
	a.open[id] = approval{subject, asked, now.Add(approvalTimeout)}
	return id
}

// take ends an entry. It returns false for an entry that is unknown, used, too
// old or of the other kind.
func (a *approvals) take(id string, asked bool) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.open[id]
	if !ok || entry.asked != asked {
		return "", false
	}
	delete(a.open, id)
	return entry.subject, a.now().Before(entry.ends)
}

// canAsk reports whether the client shows a form to the person. A client
// without modes supports forms, as in the first version of the capability.
func canAsk(req *mcp.CallToolRequest) bool {
	c := req.ClientCapabilities()
	return c != nil && c.Elicitation != nil && (c.Elicitation.Form != nil || c.Elicitation.URL == nil)
}

// approve lets the person decide. input is the complete input without the
// confirmation, and state is what the preview shows of the gateway. The caller
// runs the change only when the returned result and status are empty.
func approve[T any](ctx context.Context, s *Server, req *mcp.CallToolRequest, input, state any, confirmation string, p preview) (*mcp.CallToolResult, gated[T], bool, error) {
	var out gated[T]
	target, err := s.cfg.Target(ctx)
	if err != nil {
		return nil, out, false, err
	}
	if len(p.text()) > maxQuestion {
		return nil, out, false, errors.New("this change is too large to show to the person in one question. Nothing changed. Make a smaller change, or ask the person to use the command delino-gateway rpc")
	}
	raw, err := json.Marshal([]any{req.Params.Name, target, input, state})
	if err != nil {
		return nil, out, false, errors.New("could not encode the approval")
	}
	sum := sha256.Sum256(raw)
	subject := hex.EncodeToString(sum[:])
	if canAsk(req) {
		if len(req.Params.InputResponses) == 0 {
			return &mcp.CallToolResult{
				InputRequests: mcp.InputRequestMap{approvalName: &mcp.ElicitParams{
					Mode: "form", Message: p.text(),
					RequestedSchema: &jsonschema.Schema{Type: "object", Properties: map[string]*jsonschema.Schema{
						"approve": {Type: "boolean", Title: "Approve", Description: "Select this to make the change."},
					}, Required: []string{"approve"}},
				}},
				RequestState: s.approvals.add(subject, true),
			}, out, false, nil
		}
		answer, _ := req.Params.InputResponses[approvalName].(*mcp.ElicitResult)
		asked, ok := s.approvals.take(req.Params.RequestState, true)
		switch {
		case answer == nil || answer.Action != "accept" || answer.Content["approve"] != true:
			out.Status, out.Instructions = statusDeclined, "The person did not approve the change. Nothing changed. Do not try another way."
		case !ok || asked != subject:
			out.Status, out.Instructions = statusChanged, "The state of the gateway changed after the question, or the question is too old. Nothing changed. Call the tool again."
		default:
			return nil, out, true, nil
		}
		return nil, out, false, nil
	}
	if confirmation != "" {
		if confirmed, ok := s.approvals.take(confirmation, false); ok && confirmed == subject {
			return nil, out, true, nil
		}
		out.Status = statusChanged
		out.Instructions = "This confirmation does not belong to this input and the present state, or it was used or is too old. Nothing changed. "
	} else {
		out.Status = statusConfirm
	}
	out.Preview, out.Confirmation = &p, s.approvals.add(subject, false)
	out.Instructions += "Show the preview to the person. Only after the person agrees, call the tool again with the same input and this Confirmation. It is valid once and for 10 minutes."
	return nil, out, false, nil
}
