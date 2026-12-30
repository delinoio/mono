// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"bufio"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// Exercise the real CLI without a terminal, as over SSH. Only the browser
// client receives the signed-in user's access token.
func TestBrowserEnrollment(t *testing.T) {
	t.Parallel()
	s := newStack(t, stackOptions{noSandboxes: true})
	ctx := s.ctx(time.Minute)
	cli := exec.CommandContext(ctx, s.agentBin, "enroll", "--browser", "--name", "remote-runner")
	cli.Env = append(os.Environ(), agentBaseEnv(filepath.Join(t.TempDir(), "remote"), s.apiURL, processRuntimeEnv(s.bins))...)
	output, err := cli.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cli.ProcessState == nil {
			_ = cli.Process.Kill()
			_ = cli.Wait()
		}
	}()
	browser := ownsandv1connect.NewDeviceServiceClient(http.DefaultClient, s.apiURL, connect.WithInterceptors(bearerToken(s.userToken)), connect.WithProtoJSON())
	lines := bufio.NewScanner(output)
	var link, device string
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if strings.Contains(line, "ose_") {
			t.Fatal("terminal exposed the enrollment token")
		}
		if suffix, ok := strings.CutPrefix(line, "https://console.delino.io/ownsand/enroll/"); ok {
			link = suffix
		}
		if code, ok := strings.CutPrefix(line, "Verification code: "); ok {
			preview, err := browser.GetEnrollmentSession(ctx, connect.NewRequest(&pb.GetEnrollmentSessionRequest{OrganizationId: s.orgID, LinkCode: link}))
			if err != nil || preview.Msg.GetName() != "remote-runner" || preview.Msg.GetApproved() {
				t.Fatalf("unexpected enrollment preview: %v", err)
			}
			_, err = browser.ApproveEnrollment(ctx, connect.NewRequest(&pb.ApproveEnrollmentRequest{OrganizationId: s.orgID, LinkCode: link, VerificationCode: strings.ReplaceAll(code, "-", "")}))
			if err != nil {
				t.Fatal(err)
			}
		}
		if id, ok := strings.CutPrefix(line, "Enrolled device "); ok {
			device = strings.TrimSuffix(id, " in organization "+s.orgID)
		}
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	if err := cli.Wait(); err != nil {
		t.Fatal(err)
	}
	status, err := browser.GetEnrollmentSession(ctx, connect.NewRequest(&pb.GetEnrollmentSessionRequest{OrganizationId: s.orgID, LinkCode: link}))
	if err != nil || device == "" || status.Msg.GetDeviceId() != device {
		t.Fatalf("browser and CLI did not agree on the device: %v", err)
	}
}
