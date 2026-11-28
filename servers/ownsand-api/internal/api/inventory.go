// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"errors"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/protos/delino/ownsand/channelinventory"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// stagedInventory belongs to the channel handler and holds one initial
// inventory until its completion marker arrives.
type stagedInventory struct {
	budget channelinventory.Budget
	report *ownsandv1.StateReport
	timer  *time.Timer
	expiry <-chan time.Time
}

func (s *stagedInventory) clear() {
	if s.timer != nil {
		s.timer.Stop()
	}
	*s = stagedInventory{}
}

func (s *stagedInventory) add(env *ownsandv1.AgentEnvelope, part *ownsandv1.InventoryReportPart) (*ownsandv1.StateReport, error) {
	r := part.GetReport()
	if r.GetReportSequence() == 0 || !uuidv7.Valid(r.GetStateEpoch()) {
		return nil, errInvalid(errors.New("inventory parts require a report sequence and valid state epoch"))
	}
	if s.report != nil && (r.GetReportSequence() != s.report.GetReportSequence() || r.GetStateEpoch() != s.report.GetStateEpoch()) {
		return nil, errInvalid(errors.New("inventory parts must have the same report sequence and state epoch"))
	}
	count := channelinventory.ReportEntryCount(r)
	if count == 0 && !part.GetComplete() {
		return nil, errInvalid(errors.New("an unfinished inventory part must contain entries"))
	}
	if err := s.budget.Add(part.GetIndex(), proto.Size(&ownsandv1.ChannelRequest{Envelope: env}), count); err != nil {
		if errors.Is(err, channelinventory.ErrTransferLimit) {
			return nil, connect.NewError(connect.CodeResourceExhausted, err)
		}
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if s.report == nil {
		s.report = &ownsandv1.StateReport{ReportSequence: r.GetReportSequence(), StateEpoch: r.GetStateEpoch()}
		s.timer = time.NewTimer(channelinventory.TransferTimeout)
		s.expiry = s.timer.C
	}
	s.report.Sandboxes = append(s.report.Sandboxes, r.GetSandboxes()...)
	s.report.Snapshots = append(s.report.Snapshots, r.GetSnapshots()...)
	s.report.BuiltBaseImages = append(s.report.BuiltBaseImages, r.GetBuiltBaseImages()...)
	if !part.GetComplete() {
		return nil, nil
	}
	report := s.report
	s.clear()
	return report, nil
}
