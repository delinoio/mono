// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestSignedDeviceRPCAfterFailedSignatures(t *testing.T) {
	t.Parallel()
	for _, purpose := range []string{auth.PurposeAuthenticate, auth.PurposeConfirmRemoval} {
		t.Run(purpose, func(t *testing.T) {
			const burst = 3
			env := testenv.New(t, func(o *app.Options) {
				o.Limits.PerDevice = ratelimit.New(0.001, burst, o.Now)
			})
			org := env.NewOrg("alice")
			dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
			confirmRemoval := purpose == auth.PurposeConfirmRemoval
			if confirmRemoval {
				if err := removeDevice(org, dev.ID); err != nil {
					t.Fatal(err)
				}
			}

			ctx := t.Context()
			agent := env.Clients("").Agent
			challenge := func() []byte {
				t.Helper()
				resp, err := agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: dev.ID}))
				if err != nil {
					t.Fatal(err)
				}
				return resp.Msg.GetNonce()
			}
			call := func(ctx context.Context, nonce, signature []byte) error {
				if confirmRemoval {
					_, err := agent.ConfirmRemoval(ctx, connect.NewRequest(&ownsandv1.ConfirmRemovalRequest{
						DeviceId: dev.ID, Nonce: nonce, Signature: signature,
					}))
					return err
				}
				resp, err := agent.Authenticate(ctx, connect.NewRequest(&ownsandv1.AuthenticateRequest{
					DeviceId: dev.ID, Nonce: nonce, Signature: signature, StateEpoch: dev.Epoch,
				}))
				if err == nil && resp.Msg.GetSession().GetDeviceSessionCredential() == "" {
					return fmt.Errorf("missing device session credential")
				}
				return err
			}

			nonce := challenge()
			// An invalid signature must return while another transaction holds the device row lock.
			holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", dev.ID)
			invalidCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			for i := 0; i < 10; i++ {
				err := call(invalidCtx, nonce, make([]byte, ed25519.SignatureSize))
				if i < burst {
					if testenv.Code(err) != connect.CodeUnauthenticated {
						t.Fatalf("invalid signature %d: got %v, want unauthenticated", i+1, err)
					}
				} else if rateLimitRetry(t, err) <= 0 {
					t.Fatalf("invalid signature %d: got %v, want resource_exhausted with retry delay", i+1, err)
				}
			}
			finishFixtureLock(t, "roll back", holder.Rollback)

			nonce = challenge()
			if err := call(ctx, nonce, dev.Sign(purpose, nonce)); err != nil {
				t.Fatalf("valid signature after exhausting the failure budget: %v", err)
			}
			if confirmRemoval {
				var exists bool
				if err := env.DB.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM devices WHERE device_id = $1)", dev.ID).Scan(&exists); err != nil {
					t.Fatal(err)
				}
				if exists {
					t.Fatal("device tombstone still exists")
				}
			}
		})
	}
}
