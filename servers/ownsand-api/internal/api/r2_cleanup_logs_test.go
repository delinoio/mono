// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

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
			env.Clock.Advance(10 * time.Minute)
			env.App.Control.RunCleanupOnce(ctx)
			if jobs := cleanupJobs(t, env); len(jobs) != 0 {
				t.Fatalf("cleanup jobs after retry = %v, want none", jobs)
			}
			checkCompletions(jobID)
			t.Log("Retry committed the job deletion and logged one completion with the matching job ID.")
		})
	}
}

// TestR2CleanupFailedJobDoesNotBlockOtherJobs verifies that a persistent
// settlement failure for one due job leaves it retryable while a second due job
// still completes in the same pass.
func TestR2CleanupFailedJobDoesNotBlockOtherJobs(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	var prefixes [2]string
	var jobIDs [2]string
	for i, owner := range []string{"alice", "bob"} {
		org := env.NewOrg(owner)
		if _, err := org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
			t.Fatal(err)
		}
		prefixes[i] = "organizations/" + org.ID + "/"
		if err := env.DB.Pool.QueryRow(ctx, "SELECT job_id::text FROM r2_cleanup_jobs WHERE prefix = $1", prefixes[i]).Scan(&jobIDs[i]); err != nil {
			t.Fatal(err)
		}
	}

	// First sweep for both jobs, then make both due for the final sweep.
	env.App.Control.RunCleanupOnce(ctx)
	var finalAfter time.Time
	for _, after := range cleanupJobs(t, env) {
		if after.After(finalAfter) {
			finalAfter = after
		}
	}
	env.Clock.Advance(finalAfter.Sub(env.Clock.Now()))

	// Reject deletion of the first job only, and order it before the second job
	// so the unfixed worker selects it first and stops.
	for _, stmt := range []string{
		`CREATE FUNCTION reject_cleanup_delete() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'test: rejected cleanup job deletion';
			END $$`,
		"CREATE TRIGGER reject_cleanup_delete BEFORE DELETE ON r2_cleanup_jobs FOR EACH ROW WHEN (OLD.job_id = '" + jobIDs[0] + "') EXECUTE FUNCTION reject_cleanup_delete()",
		"UPDATE r2_cleanup_jobs SET next_attempt_time = '2000-01-01T00:00:00Z' WHERE job_id = '" + jobIDs[0] + "'",
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	env.App.Control.RunCleanupOnce(ctx)
	jobs := cleanupJobs(t, env)
	if _, ok := jobs[prefixes[0]]; !ok || len(jobs) != 1 {
		t.Fatalf("cleanup jobs after pass = %v, want only %q", jobs, prefixes[0])
	}
	logs := env.Logs.String()
	if !strings.Contains(logs, `"msg":"r2_cleanup_job_failed"`) || !strings.Contains(logs, jobIDs[0]) {
		t.Fatal("missing cleanup job failure log for the first job")
	}
	var completed []string
	for line := range strings.SplitSeq(logs, "\n") {
		var record struct {
			Message string `json:"msg"`
			JobID   string `json:"job_id"`
		}
		if json.Unmarshal([]byte(line), &record) == nil && record.Message == "r2_cleanup_completed" {
			completed = append(completed, record.JobID)
		}
	}
	if !slices.Equal(completed, []string{jobIDs[1]}) {
		t.Fatalf("completion log job IDs = %q, want %q", completed, []string{jobIDs[1]})
	}

	// Once the failure clears, a later pass settles the retained job.
	if _, err := env.DB.Pool.Exec(ctx, "DROP TRIGGER reject_cleanup_delete ON r2_cleanup_jobs"); err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(10 * time.Minute)
	env.App.Control.RunCleanupOnce(ctx)
	if jobs := cleanupJobs(t, env); len(jobs) != 0 {
		t.Fatalf("cleanup jobs after retry = %v, want none", jobs)
	}
}
