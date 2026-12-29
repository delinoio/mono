// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
)

func TestFinishedRunsUpgrade(t *testing.T) {
	ctx := t.Context()
	fixture := dbfixture.Fixture{
		EnvVar:     "SANDFLOW_TEST_DATABASE_URL",
		NamePrefix: "sandflow_upgrade_",
		Migrate: func(ctx context.Context, url string, version int64) error {
			d, err := Open(ctx, url)
			if err != nil {
				return err
			}
			defer d.Close()
			return d.migrate(ctx, version)
		},
	}
	d, err := Open(ctx, fixture.NewURLAtVersion(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	finished := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	summary := func(status v1.Status) []byte {
		t.Helper()
		raw, err := proto.Marshal(&v1.Run{Status: status, UpdatedAt: timestamppb.New(finished)})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	const (
		workflow  = "00000000-0000-0000-0000-000000000001"
		archived  = "00000000-0000-0000-0000-000000000101"
		cancelled = "00000000-0000-0000-0000-000000000102"
		late      = "00000000-0000-0000-0000-000000000100"
	)
	exec("INSERT INTO workflows (workflow_id,owner_id,definition) VALUES($1,'owner','')", workflow)
	// The first batch has only waiting rows. Later rows must still be visited.
	exec(`INSERT INTO runs (run_id,workflow_id,state,summary)
 SELECT ('00000000-0000-0000-0000-' || lpad(n::text,12,'0'))::uuid,$1,'',$2
 FROM generate_series(1,100) AS n`, workflow, summary(v1.Status_STATUS_WAITING))
	exec(`INSERT INTO runs (run_id,workflow_id,summary,archive_sha256,archive_size,archive_after)
 VALUES($1,$2,$3,$4,10,NULL)`, archived, workflow, summary(v1.Status_STATUS_SUCCEEDED), make([]byte, 32))
	exec("INSERT INTO runs (run_id,workflow_id,state,summary) VALUES($1,$2,'',$3)",
		cancelled, workflow, summary(v1.Status_STATUS_CANCELLED))
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(wantFinished, wantUnfinished int) {
		t.Helper()
		var gotFinished, gotUnfinished, incorrectTime int
		err := d.Pool.QueryRow(ctx, `SELECT count(finished_at),count(*) FILTER (WHERE finished_at IS NULL),
 count(*) FILTER (WHERE finished_at<>$1) FROM runs`, finished).Scan(&gotFinished, &gotUnfinished, &incorrectTime)
		if err != nil || gotFinished != wantFinished || gotUnfinished != wantUnfinished || incorrectTime != 0 {
			t.Fatalf("finished = %d, unfinished = %d, incorrect time = %d, error = %v",
				gotFinished, gotUnfinished, incorrectTime, err)
		}
	}
	check(2, 100)
	// An older replica can still cancel a run without setting finished_at.
	exec("UPDATE runs SET summary=$2 WHERE run_id=$1", late, summary(v1.Status_STATUS_CANCELLED))
	check(2, 100)
	if err := d.ReconcileFinishedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	check(3, 99)
}
