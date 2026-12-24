// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"context"
	"strings"
	"sync"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/proto"
)

const (
	// maximumAccountText limits the names that an agent reports.
	maximumAccountText = 1 << 10
	// maximumProgress limits one step of a login. A shorter URL or code would
	// not work.
	maximumProgress = 64 << 10
)

// ListAgents reads the status of all agents at the same time.
func ListAgents(ctx context.Context, drivers []agent.Driver) *byoav1.ListAgentsResponse {
	response := &byoav1.ListAgentsResponse{Agents: make([]*byoav1.AgentStatus, len(drivers))}
	var reading sync.WaitGroup
	for i, driver := range drivers {
		reading.Go(func() { response.Agents[i] = readStatus(ctx, driver) })
	}
	reading.Wait()
	return response
}

// readStatus returns a status that fits in a message. Some names come from the
// text output of an agent, which can be long or invalid UTF-8.
func readStatus(ctx context.Context, driver agent.Driver) *byoav1.AgentStatus {
	status := driver.Status(ctx)
	if account := status.GetAccount(); account != nil {
		account.DisplayName = accountText(account.GetDisplayName())
		account.PlanName = accountText(account.GetPlanName())
	}
	return status
}

func accountText(text string) string {
	if len(text) > maximumAccountText {
		// This can cut a character, which the next step removes.
		text = text[:maximumAccountText]
	}
	return strings.ToValidUTF8(text, "")
}

// login runs a login. It stops one whose page or code no client can use.
func login(ctx context.Context, driver agent.Driver, method byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	err := driver.Login(ctx, method, func(step *byoav1.LoginProgress) {
		// Marshal also fails for invalid UTF-8.
		if encoded, err := proto.Marshal(step); err != nil || len(encoded) > maximumProgress {
			stop(agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the agent sent a login page or code that is not usable"))
			return
		}
		progress(step)
	})
	if err != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}
