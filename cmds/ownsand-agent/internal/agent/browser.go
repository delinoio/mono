// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sysinfo"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var (
	linkPattern    = regexp.MustCompile("^[A-Z2-7]{26,64}$")
	codePattern    = regexp.MustCompile("^[A-Z2-7]{8}$")
	errLinkExpired = errors.New("enrollment link expired or closed. Run ownsand-agent enroll again")
)

// EnrollInBrowser keeps the login on the approving user's device.
func EnrollInBrowser(ctx context.Context, st *store.Store, cp *cpclient.Client, name string, out io.Writer, logger *slog.Logger) (*store.Identity, error) {
	return enroll(ctx, st, cp, "", name, "", out, logger)
}

func browserApproval(ctx context.Context, cp *cpclient.Client, publicKey []byte, name, expected string, out io.Writer) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	start, stop := cp.EnrollContext(ctx)
	response, err := cp.Agent.StartEnrollment(start, connect.NewRequest(&pb.StartEnrollmentRequest{
		PublicKey: publicKey, Name: name, HostOs: sysinfo.HostOS(), Arch: sysinfo.Arch(), AgentVersion: version.Version, ExpectedOrganizationId: expected,
	}))
	stop()
	if err != nil {
		return "", "", fmt.Errorf("cannot start browser enrollment (%s)", connect.CodeOf(err))
	}
	link, code, token := response.Msg.GetLinkCode(), response.Msg.GetVerificationCode(), response.Msg.GetEnrollmentToken()
	if !linkPattern.MatchString(link) || !codePattern.MatchString(code) || token == "" {
		return "", "", errors.New("invalid enrollment instructions")
	}
	if _, err := fmt.Fprintf(out, "Open this link on a device you trust and select your organization:\n\n  https://console.delino.io/ownsand/enroll/%s\n\nVerification code: %s-%s\nKeep this code private. The link expires in 10 minutes.\nWaiting for approval...\n", link, code[:4], code[4:]); err != nil {
		return "", "", err
	}
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", "", errLinkExpired
			}
			return "", "", ctx.Err()
		case <-time.After(6 * time.Second):
		}
		if deadline, _ := ctx.Deadline(); !time.Now().Before(deadline) {
			return "", "", errLinkExpired
		}
		poll, stop := cp.EnrollContext(ctx)
		status, err := cp.Agent.PollEnrollment(poll, connect.NewRequest(&pb.PollEnrollmentRequest{LinkCode: link, EnrollmentToken: token}))
		stop()
		if err != nil {
			switch connect.CodeOf(err) {
			case connect.CodeNotFound:
				return "", "", errLinkExpired
			case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeResourceExhausted:
				continue
			default:
				return "", "", fmt.Errorf("cannot check enrollment (%s)", connect.CodeOf(err))
			}
		}
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		org := status.Msg.GetOrganizationId()
		if org == "" {
			continue
		}
		if _, err := uuidv7.Parse(org); err != nil {
			return "", "", errors.New("invalid enrollment organization")
		}
		if expected != "" && !strings.EqualFold(org, expected) {
			return "", "", ErrPendingOrganization
		}
		return token, strings.ToLower(org), nil
	}
}
