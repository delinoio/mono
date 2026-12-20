// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// watchJobDetailsGate is a pgx query tracer that pauses the first GitHub job
// details query of the test, which is the read that follows the request read
// of a WatchQueue batch.
type watchJobDetailsGate struct {
	blocked chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (g *watchJobDetailsGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if !strings.Contains(q.SQL, "FROM github_jobs WHERE organization_id = $1 AND request_id = ANY") {
		return ctx
	}
	g.once.Do(func() {
		close(g.blocked)
		select {
		case <-g.resume:
		case <-ctx.Done():
		}
	})
	return ctx
}

func (*watchJobDetailsGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// seedQueuedGitHubRequest inserts a queued GITHUB_JOB request with its
// github_jobs row.
func seedQueuedGitHubRequest(t *testing.T, ctx context.Context, env *testenv.Env, orgID string) (string, *sandrunv1.GitHubJob) {
	t.Helper()
	wantJob := &sandrunv1.GitHubJob{
		GithubInstallationId: 123, GithubJobId: 456, GithubWorkflowRunId: 789,
		RepositoryFullName: "example/project", JobName: "test",
	}
	var requestID string
	if err := env.DB.Pool.QueryRow(ctx, `WITH queued AS (
		INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
			state, priority, queue_time, queue_deadline, create_time, update_time)
		VALUES (gen_random_uuid(), $1, gen_random_uuid(), $2, $3, $4::bigint::text,
			$5, $6, now(), now() + interval '1 hour', now(), now())
		RETURNING request_id
	)
	INSERT INTO github_jobs (request_id, organization_id, github_installation_id, github_job_id,
		github_workflow_run_id, repository_full_name, job_name)
	SELECT request_id, $1, $7, $4, $8, $9, $10 FROM queued
	RETURNING request_id::text`, orgID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB),
		int16(work.SourceGitHub), wantJob.GetGithubJobId(), int16(watchRequestOpen),
		int16(sandrunv1.Priority_PRIORITY_NORMAL), wantJob.GetGithubInstallationId(),
		wantJob.GetGithubWorkflowRunId(), wantJob.GetRepositoryFullName(), wantJob.GetJobName()).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	return requestID, wantJob
}

// TestWatchQueueJobDetailsInRequestSnapshot pauses a WatchQueue batch between
// its request read and its GitHub job details read, completes the owner's
// DeleteOrganization (which cascades to the request and its job row) in that
// gap and resumes the batch. The batch must still send the request with every
// job field, because it reads the job details in the snapshot that supplied the
// request. The next poll finds the membership gone and ends with not_found.
func TestWatchQueueJobDetailsInRequestSnapshot(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"initial snapshot", "later poll"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			gate := &watchJobDetailsGate{blocked: make(chan struct{}), resume: make(chan struct{})}
			release := sync.OnceFunc(func() { close(gate.resume) })
			defer release()
			env := testenv.New(t,
				testenv.WithLayerOptions(layers.Options{
					OwnSand: ownsandfake.New(),
					WatchQueueTiming: work.WatchQueueTiming{
						Lifetime: time.Minute, Poll: 50 * time.Millisecond, Keepalive: time.Hour, StreamsPerUser: 1,
					},
				}, &layers.Layers{}),
				func(o *app.Options) {
					cfg := o.DB.Pool.Config()
					cfg.ConnConfig.Tracer = gate
					// The gate holds the watch's read transaction while
					// DeleteOrganization runs on the same pool.
					cfg.MaxConns = max(cfg.MaxConns, 8)
					pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(pool.Close)
					o.DB = &db.DB{Pool: pool}
				})
			env.StopBackground()
			org := env.NewOrg("alice")
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			var requestID string
			var wantJob *sandrunv1.GitHubJob
			var watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
			if phase == "initial snapshot" {
				requestID, wantJob = seedQueuedGitHubRequest(t, ctx, env, org.ID)
				type opened struct {
					stream *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
					err    error
				}
				done := make(chan opened, 1)
				go func() {
					stream, err := env.User(org.Member).Work.WatchQueue(ctx, connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID}))
					done <- opened{stream, err}
				}()
				defer func() {
					release()
					if watch != nil {
						_ = watch.Close()
					}
				}()
				select {
				case <-gate.blocked:
				case <-ctx.Done():
					t.Fatal("the initial snapshot did not reach its job details read")
				}
				deleteOrganization(t, ctx, env, org)
				release()
				result := <-done
				if result.err != nil {
					t.Fatal(result.err)
				}
				watch = result.stream
			} else {
				watch = startQueueWatch(t, ctx, env, org)
				defer watch.Close()
				defer release()
				if event := nextQueueWatchEvent(t, watch); event.GetSnapshotComplete() == nil {
					t.Fatalf("expected snapshot_complete, got %v", event)
				}
				requestID, wantJob = seedQueuedGitHubRequest(t, ctx, env, org.ID)
				select {
				case <-gate.blocked:
				case <-ctx.Done():
					t.Fatal("the poll did not reach its job details read")
				}
				deleteOrganization(t, ctx, env, org)
				release()
			}

			got := nextQueueWatchEvent(t, watch).GetRequest()
			if got.GetRequestId() != requestID || got.GetState() != watchRequestOpen || !proto.Equal(got.GetGithubJob(), wantJob) {
				t.Fatalf("batch sent %v, want open request %s with job %v", got, requestID, wantJob)
			}
			if phase == "initial snapshot" {
				if event := nextQueueWatchEvent(t, watch); event.GetSnapshotComplete() == nil {
					t.Fatalf("expected snapshot_complete after the request, got %v", event)
				}
			}
			if watch.Receive() {
				t.Fatalf("unexpected event after the organization was deleted: %v", watch.Msg())
			}
			if err := watch.Err(); connect.CodeOf(err) != connect.CodeNotFound {
				t.Fatalf("final status = %v, want not_found", err)
			}
			t.Logf("the %s batch sent the complete job details and the next poll ended with not_found", phase)
		})
	}
}

func deleteOrganization(t *testing.T, ctx context.Context, env *testenv.Env, org testenv.Org) {
	t.Helper()
	if err := deleteSandRunOrg(ctx, env, org); err != nil {
		t.Fatalf("DeleteOrganization: %v", err)
	}
}
