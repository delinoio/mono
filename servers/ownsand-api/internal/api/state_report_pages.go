// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"errors"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	// At the transport limit, 16 pages hold at most 32 MiB of encoded data.
	maxStateReportPages = 16
	// Limit decoded entries as well as bytes. Small entries still allocate
	// objects and consume space in the reconciliation maps.
	maxStateReportSnapshots = 200_000
)

// stateReportAssembly belongs to one channel. While it holds a partial report
// it accepts only consecutive pages, so heartbeats cannot extend the existing
// channel watchdog. There are no database writes until the final page.
type stateReportAssembly struct {
	report   *ownsandv1.StateReport
	nextPage uint32
}

// invalidStateEpochError reports a first state report page whose state_epoch
// is not a canonical UUID v7. It wraps the invalid-argument wire error and
// carries the value length, so that the channel loop emits the same rejection
// diagnostics without the raw epoch.
type invalidStateEpochError struct{ valueBytes int }

func (e *invalidStateEpochError) Error() string {
	return "invalid state_epoch: must be a canonical UUID v7"
}

// Unwrap keeps the wire status invalid argument.
func (e *invalidStateEpochError) Unwrap() error { return errInvalidf("%s", e.Error()) }

// receive returns nil for an empty channel opener or an incomplete report.
func (a *stateReportAssembly) receive(env *ownsandv1.AgentEnvelope, reconciled bool) (*ownsandv1.AgentEnvelope, error) {
	wrapped, isPage := env.GetMessage().(*ownsandv1.AgentEnvelope_StateReportPage)
	if !isPage {
		if a.report != nil {
			return nil, errInvalidf("state report pages must be consecutive")
		}
		if env.GetMessage() == nil {
			// An unrecognized payload also leaves the oneof unset.
			if env == nil || len(env.ProtoReflect().GetUnknown()) != 0 {
				return nil, errInvalidf("missing agent envelope message")
			}
			return nil, nil
		}
		return env, nil
	}
	if reconciled && !wrapped.StateReportPage.GetFinalPage() {
		return nil, errInvalidf("only the initial report may span multiple pages")
	}
	page := wrapped.StateReportPage
	report := page.GetReport()
	if report == nil || page.GetPageIndex() != a.nextPage {
		return nil, errInvalidf("missing or out-of-order state report page")
	}
	if a.nextPage+1 == maxStateReportPages && !page.GetFinalPage() {
		return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many state report pages"))
	}

	if len(report.GetSnapshots()) > maxStateReportSnapshots-len(a.report.GetSnapshots()) {
		return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many snapshots in state report pages"))
	}

	if a.report == nil {
		if !reconciled && !uuidv7.Valid(report.GetStateEpoch()) {
			return nil, &invalidStateEpochError{valueBytes: len(report.GetStateEpoch())}
		}
		a.report = report
	} else {
		if report.GetReportSequence() != 0 || report.GetStateEpoch() != "" ||
			len(report.GetSandboxes()) != 0 || len(report.GetBuiltBaseImages()) != 0 || len(report.GetSnapshots()) == 0 {
			return nil, errInvalidf("a continuation state report page must contain only snapshots")
		}
		a.report.Snapshots = append(a.report.Snapshots, report.GetSnapshots()...)
	}
	if !page.GetFinalPage() {
		a.nextPage++
		return nil, nil
	}
	page.Report = a.report
	*a = stateReportAssembly{}
	return env, nil
}
