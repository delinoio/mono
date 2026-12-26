// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestR2CleanupKeepsJobAfterRedirectedDelete runs the final sweep against an
// R2 endpoint that redirects DeleteObject without deleting the object. The job
// must stay retryable until a direct response confirms the deletion.
func TestR2CleanupKeepsJobAfterRedirectedDelete(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		direct int
	}{
		{"deleted", http.StatusNoContent},
		{"already absent", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			org := env.NewOrg("alice")
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			if _, err := org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
				t.Fatal(err)
			}
			prefix := "organizations/" + org.ID + "/"
			if _, err := env.DB.Pool.Exec(ctx, "UPDATE r2_cleanup_jobs SET first_sweep_done = true WHERE prefix = $1", prefix); err != nil {
				t.Fatal(err)
			}
			env.Clock.Advance(20 * time.Minute)

			var redirect atomic.Bool
			redirect.Store(true)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/moved":
					w.WriteHeader(http.StatusOK)
				case r.Method == http.MethodGet:
					_, _ = w.Write([]byte("<ListBucketResult><Contents><Key>" + prefix + "1</Key><Size>1</Size></Contents></ListBucketResult>"))
				case redirect.Load():
					http.Redirect(w, r, "/moved", http.StatusFound)
				default:
					w.WriteHeader(tc.direct)
				}
			}))
			t.Cleanup(server.Close)
			control := api.NewControl(&api.Service{
				DB: env.DB, Logger: env.Logger, Now: env.Clock.Now, Lease: env.App.Lease,
				Objects: &objectstore.R2{Endpoint: server.URL, Bucket: "bucket", AccessKeyID: "fixture", SecretAccessKey: "test", Client: server.Client()},
			})

			control.RunCleanupOnce(ctx)
			var attempts int
			var nextAttempt time.Time
			if err := env.DB.Pool.QueryRow(ctx, "SELECT attempts, next_attempt_time FROM r2_cleanup_jobs WHERE prefix = $1", prefix).
				Scan(&attempts, &nextAttempt); err != nil {
				t.Fatal(err)
			}
			if attempts != 1 || !nextAttempt.Equal(env.Clock.Now().Add(2*time.Second)) {
				t.Fatalf("cleanup retry state = (%d, %v)", attempts, nextAttempt)
			}

			redirect.Store(false)
			env.Clock.Advance(2 * time.Second)
			control.RunCleanupOnce(ctx)
			if jobs := cleanupJobs(t, env); len(jobs) != 0 {
				t.Fatalf("retired cleanup job remains: %v", jobs)
			}
		})
	}
}
