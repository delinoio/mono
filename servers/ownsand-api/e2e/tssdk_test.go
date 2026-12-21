// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/internal/procgroup"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

const typeScriptSDKPipeDrainDelay = 2 * time.Second

const (
	// typeScriptSDKCaseTimeout is the Rstest deadline of one case in
	// packages/ownsand-sdk/src/e2e.test.ts (TEST_TIMEOUT_MS). It includes the
	// 130-second body budget and the cleanup steps after the body.
	typeScriptSDKCaseTimeout = 180 * time.Second
	// typeScriptSDKCaseCount is the number of cases in that file. The pinned
	// Rstest runner awaits each case before it starts the next, so the cases
	// run one after the other in a single launcher run.
	typeScriptSDKCaseCount = 2
	// typeScriptSDKLauncherOverhead is the allowance for `pnpm exec` and Rstest
	// startup and for result reporting around the cases.
	typeScriptSDKLauncherOverhead = time.Minute
)

// typeScriptSDKLauncherBudget returns the launcher deadline: every case at
// its full deadline, one after the other, plus the startup and reporting
// allowance. With the values above it is seven minutes; a five-minute
// deadline could stop the second case during its cleanup.
func typeScriptSDKLauncherBudget(caseTimeout time.Duration, cases int, overhead time.Duration) time.Duration {
	return time.Duration(cases)*caseTimeout + overhead
}

// TestTypeScriptSDKRelay runs packages/ownsand-sdk/src/e2e.test.ts against
// the real control plane and agent over the relay. It needs the workspace
// dependencies (`pnpm install`) and is skipped when pnpm is not on PATH.
func TestTypeScriptSDKRelay(t *testing.T) {
	t.Parallel()
	requireE2E(t)
	pnpm, err := exec.LookPath("pnpm")
	if err != nil {
		t.Skip("pnpm is not on PATH; skipping the TypeScript SDK end-to-end test")
	}
	s := newStack(t)
	control := s.billingControl()
	commandCtx, cancel := context.WithTimeout(t.Context(),
		typeScriptSDKLauncherBudget(typeScriptSDKCaseTimeout, typeScriptSDKCaseCount, typeScriptSDKLauncherOverhead))
	defer cancel()
	cmd := exec.CommandContext(commandCtx, pnpm, "exec", "rstest", "run", "src/e2e.test.ts")
	cmd.Dir = filepath.Join(moduleRoot(t), "packages", "ownsand-sdk")
	cmd.Env = append(os.Environ(),
		"OWNSAND_E2E_API_URL="+s.apiURL,
		"OWNSAND_E2E_API_KEY="+s.apiKey,
		"OWNSAND_E2E_ORG="+s.orgID,
		"OWNSAND_E2E_BILLING_URL="+control.URL,
	)
	out, err := runTypeScriptSDKCommand(cmd)
	if err != nil {
		t.Fatalf("TypeScript SDK end-to-end test: %v\n%s", err, out)
	}
	t.Logf("TypeScript SDK end-to-end test:\n%s", out)
	// Give the asynchronous log scanner its own wait after the command exits.
	s.requireAPILogMessages(t.Context(), t, "billing_sandbox_paused", "billing_sandbox_resumed")
}

// typeScriptSDKMaxOutput is the most launcher output that
// runTypeScriptSDKCommand keeps. A longer output keeps its tail, where
// test failures print.
const typeScriptSDKMaxOutput = 1 << 20

// tailBuffer is an io.Writer that keeps the last max bytes written to it
// and counts the bytes that it dropped. The stdout and stderr copiers of
// one command may write to it at the same time.
type tailBuffer struct {
	mu      sync.Mutex
	max     int
	buf     []byte
	dropped int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.max; over > 0 {
		b.buf = append(b.buf[:0], b.buf[over:]...)
		b.dropped += over
	}
	return n, nil
}

// Bytes returns the kept output, after a marker line when output was dropped.
func (b *tailBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dropped == 0 {
		return slices.Clone(b.buf)
	}
	return append([]byte(fmt.Sprintf("[%d earlier output bytes dropped]\n", b.dropped)), b.buf...)
}

// runTypeScriptSDKCommand runs cmd and returns its combined output, capped
// at typeScriptSDKMaxOutput bytes. On Linux and macOS it starts cmd in its
// own process group and, once cmd.Run returns for any reason, kills that
// group so that no descendant of the launcher outlives the call. The
// result stays distinguishable:
//
//   - nil: the launcher exited with status 0 and released its output pipes.
//   - *exec.ExitError: the launcher failed or was killed. os/exec reports
//     this error, not exec.ErrWaitDelay, even when a descendant still held
//     an output pipe at the drain deadline.
//   - exec.ErrWaitDelay: the launcher exited with status 0 but a descendant
//     held an output pipe until the drain deadline.
//   - the context error or an error that wraps it: the context ended and
//     cmd.Cancel killed the group.
//
// A failure of the final group kill other than ESRCH (the group is already
// gone) is joined to that result.
func runTypeScriptSDKCommand(cmd *exec.Cmd) ([]byte, error) {
	if runtime.GOOS != "windows" {
		procgroup.Set(cmd)
		cmd.Cancel = func() error {
			err := procgroup.Signal(cmd.Process, syscall.SIGKILL)
			if errors.Is(err, syscall.ESRCH) {
				// Preserve the normal exit result if the group already exited.
				return os.ErrProcessDone
			}
			return err
		}
	}
	// Bound draining even if a descendant still holds an output pipe.
	cmd.WaitDelay = typeScriptSDKPipeDrainDelay
	out := &tailBuffer{max: typeScriptSDKMaxOutput}
	// The same writer for both streams keeps their output in write order.
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if runtime.GOOS != "windows" && cmd.Process != nil {
		// The launcher can exit and leave a descendant, for example pnpm
		// leaving rstest, that keeps running and holds the output pipes. Kill
		// the whole group now. The group still exists while any member runs,
		// so its ID cannot name another process.
		if killErr := procgroup.Signal(cmd.Process, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
			err = errors.Join(err, fmt.Errorf("kill the launcher process group: %w", killErr))
		}
	}
	return out.Bytes(), err
}

// billingControlPath is the path prefix of the billing control endpoint.
const billingControlPath = "/billing/"

// billingControlTarget is a billing status that the billing control endpoint
// applies.
type billingControlTarget struct {
	// status is the status of the billing account in the fake
	// delino-accounts.
	status accountsv1.BillingStatus
	// blockedFor is how long ago the non-payment started; zero for ALLOWED.
	// A suspension starts 3 days after the block.
	blockedFor time.Duration
	// phase is the billing phase that the control plane must apply.
	phase ownsandv1.BillingPhase
}

// billingControlTargets maps the last path segment of a billing control
// request to the status that it applies. The names match the
// BillingControlStatus enum of packages/ownsand-sdk/src/e2e.test.ts.
var billingControlTargets = map[string]billingControlTarget{
	"suspended": {accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED, 72 * time.Hour, ownsandv1.BillingPhase_BILLING_PHASE_SUSPENDED},
	"allowed":   {accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, 0, ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED},
}

// billingControl serves the billing control endpoint of the TypeScript SDK
// end-to-end test on loopback. `POST /billing/<status>` sets the status of
// the suite's billing account in the fake delino-accounts and applies it at
// once with a repeated link of the user, as linkBilling does; the API key
// of the TypeScript test cannot link. It answers 200 when the control plane
// applied the billing phase of the status.
func (s *stack) billingControl() *httptest.Server {
	s.t.Helper()
	// The token is signed here because the handler goroutines must not call
	// t.Fatal; it is valid for an hour, longer than the test.
	tok := s.userToken()
	billingSvc := ownsandv1connect.NewBillingServiceClient(http.DefaultClient, s.apiURL,
		connect.WithInterceptors(bearerToken(func() string { return tok })))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, billingControlPath)
		target, known := billingControlTargets[name]
		if r.Method != http.MethodPost || !ok || !known {
			http.Error(w, "unknown billing control request", http.StatusNotFound)
			return
		}
		var blockedSince time.Time
		if target.blockedFor > 0 {
			blockedSince = time.Now().Add(-target.blockedFor)
		}
		s.accounts.SetAccountStatus(s.billingAccountID, target.status, blockedSince)
		resp, err := billingSvc.LinkBillingAccount(r.Context(), connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{OrganizationId: s.orgID, BillingAccountId: s.billingAccountID}))
		if err != nil {
			http.Error(w, "LinkBillingAccount: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if got := resp.Msg.GetBilling().GetPhase(); got != target.phase {
			http.Error(w, fmt.Sprintf("billing phase = %v, want %v", got, target.phase), http.StatusInternalServerError)
			return
		}
		fmt.Fprintln(w, target.phase)
	}))
	s.t.Cleanup(srv.Close)
	return srv
}
