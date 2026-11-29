// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

// OwnSand keeps a create key for 24 hours after its reservation. Use the
// earlier SandRun reservation time and allow an hour for clock skew and
// delivery. Require the entire RPC budget to fit before the cutoff.
const (
	createReplayWindow  = 23 * time.Hour
	createSandboxAbsent = "sandbox_absent_after_create_replay_cutoff"
)

func (e *Engine) canReplayCreate(r *Runner) bool {
	now := e.svc.NowUTC()
	return !now.Before(r.CreateTime) &&
		now.Add(e.timing.createTimeout()).Before(r.CreateTime.Add(createReplayWindow))
}

// findCreatedSandbox checks all pages of the linked OwnSand organization.
// A nil sandbox with no error means the complete list had no live match.
func (e *Engine) findCreatedSandbox(ctx context.Context, client ownsandclient.Client, r *Runner, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error) {
	// A previous replay may still be in flight after there is too little
	// time to start another one. Wait for its budget before reading absence.
	if e.svc.NowUTC().Before(r.CreateTime.Add(createReplayWindow)) {
		return nil, errors.New("the runner sandbox create window has not settled")
	}
	ctx, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
	defer cancel()

	var match *ownsandv1.Sandbox
	tokens := map[string]bool{}
	token := ""
	for {
		page, err := client.ListSandboxPage(ctx, token)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if page == nil {
			return nil, errors.New("OwnSand returned no sandbox page")
		}
		for _, sb := range page.GetSandboxes() {
			if sb == nil {
				return nil, errors.New("OwnSand returned an empty sandbox entry")
			}
			labels := sb.GetLabels()
			if ownsand.IsTerminal(sb.GetState()) || labels[ownsandclient.LabelRunnerID] != r.ID {
				continue
			}
			if match != nil {
				return nil, errors.New("multiple active OwnSand sandboxes have the same runner label")
			}
			if sb.GetSandboxId() == "" || sb.GetDeviceId() == "" ||
				labels[ownsandclient.LabelOrganizationID] != r.OrganizationID ||
				labels[ownsandclient.LabelRunnerProfileID] != r.ProfileID ||
				!proto.Equal(sb.GetSource(), req.GetSource()) ||
				!proto.Equal(sb.GetResources(), req.GetResources()) {
				return nil, errors.New("OwnSand sandbox identity conflicts with the stored runner create request")
			}
			if _, known := ownsandv1.SandboxState_name[int32(sb.GetState())]; !known || sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED {
				return nil, errors.New("OwnSand returned an unknown sandbox state")
			}
			match = sb
		}
		token = page.GetNextPageToken()
		if token == "" {
			return match, nil
		}
		if tokens[token] || len(page.GetSandboxes()) == 0 {
			return nil, errors.New("OwnSand sandbox listing did not advance")
		}
		tokens[token] = true
	}
}

func (e *Engine) logCreateLookupError(ctx context.Context, r *Runner, err error) {
	e.svc.Logger.WarnContext(ctx, "runner_create_reconciliation_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
}
