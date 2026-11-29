// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestR2CleanupCompletionLogAfterCommit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		trigger string
	}{
		{"delete failure", "CREATE TRIGGER reject_cleanup_delete BEFORE DELETE ON r2_cleanup_jobs"},
		{"commit failure", "CREATE CONSTRAINT TRIGGER reject_cleanup_delete AFTER DELETE ON r2_cleanup_jobs DEFERRABLE INITIALLY DEFERRED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx := t.Context()
			org := env.NewOrg("alice")
			if _, err := org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
				t.Fatal(err)
			}
			prefix := "organizations/" + org.ID + "/"
			var jobID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT job_id::text FROM r2_cleanup_jobs WHERE prefix = $1", prefix).Scan(&jobID); err != nil {
				t.Fatal(err)
			}
			checkCompletions := func(want ...string) {
				t.Helper()
				var got []string
				for line := range strings.SplitSeq(env.Logs.String(), "\n") {
					var record struct {
						Message string `json:"msg"`
						JobID   string `json:"job_id"`
					}
					if json.Unmarshal([]byte(line), &record) == nil && record.Message == "r2_cleanup_completed" {
						got = append(got, record.JobID)
					}
				}
				if !slices.Equal(got, want) {
					t.Fatalf("cleanup completion log job IDs = %q, want %q", got, want)
				}
			}

			env.App.Control.RunCleanupOnce(ctx)
			checkCompletions()
			finalAfter := cleanupJobs(t, env)[prefix]
			env.Clock.Advance(finalAfter.Sub(env.Clock.Now()))
			env.Objects.PutObject(prefix+"late-object", []byte("fixture"))

			for _, stmt := range []string{
				`CREATE FUNCTION reject_cleanup_delete() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN
						RAISE EXCEPTION 'test: rejected cleanup job deletion';
					END $$`,
				tc.trigger + " FOR EACH ROW EXECUTE FUNCTION reject_cleanup_delete()",
			} {
				if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}

			env.App.Control.RunCleanupOnce(ctx)
			if objects, err := env.Objects.ListPrefix(ctx, prefix); err != nil || len(objects) != 0 {
				t.Fatalf("objects after final sweep = %v, error = %v", objects, err)
			}
			var retainedID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT job_id::text FROM r2_cleanup_jobs WHERE prefix = $1", prefix).Scan(&retainedID); err != nil || retainedID != jobID {
				t.Fatalf("cleanup job after rollback = %q, error = %v, want %q", retainedID, err, jobID)
			}
			if logs := env.Logs.String(); !strings.Contains(logs, `"msg":"r2_cleanup_job_failed"`) || !strings.Contains(logs, "test: rejected cleanup job deletion") {
				t.Fatal("missing cleanup job failure log")
			}
			checkCompletions()
			t.Log("Final sweep removed the object. PostgreSQL retained the job, and the worker logged zero completions.")

			if _, err := env.DB.Pool.Exec(ctx, "DROP TRIGGER reject_cleanup_delete ON r2_cleanup_jobs"); err != nil {
				t.Fatal(err)
			}
			env.App.Control.RunCleanupOnce(ctx)
			if jobs := cleanupJobs(t, env); len(jobs) != 0 {
				t.Fatalf("cleanup jobs after retry = %v, want none", jobs)
			}
			checkCompletions(jobID)
			t.Log("Retry committed the job deletion and logged one completion with the matching job ID.")
		})
	}
}
