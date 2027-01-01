// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
)

func TestOpenCanceledPingReturnsNoDB(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d, err := Open(ctx, "postgres://user:password@127.0.0.1:5432/database")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Open error = %v, want context.Canceled", err)
	}
	if d != nil {
		d.Close()
		t.Fatal("Open returned a database after its ping failed")
	}
}

func TestMigrateRunFinishTimes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fixture := dbfixture.Fixture{EnvVar: "SANDFLOW_TEST_DATABASE_URL", NamePrefix: "sandflow_finish_"}
	d, err := Open(ctx, fixture.NewEmptyURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	migrations, err := fs.Sub(files, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB := stdlib.OpenDBFromPool(d.Pool)
	defer sqlDB.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 6); err != nil {
		t.Fatal(err)
	}

	const workflow = "0191baab-7179-75ec-a104-000000000001"
	endedAt := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	summary := func(status v1.Status, updatedAt *timestamppb.Timestamp) []byte {
		t.Helper()
		data, err := proto.Marshal(&v1.Run{Status: status, UpdatedAt: updatedAt})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO workflows(workflow_id,owner_id,definition) VALUES($1,'owner',$2)", workflow, []byte{})
	// The first batch contains only waiting runs. Continue scanning past it.
	exec(`INSERT INTO runs(run_id,workflow_id,state,summary)
 SELECT ('0191baab-7179-75ec-a104-'||lpad(to_hex(i),12,'0'))::uuid,$1,$2,$3
 FROM generate_series(1,$4::integer) AS i`, workflow, []byte("{}"), summary(v1.Status_STATUS_WAITING, nil), finishedRunsBatchSize)
	const succeeded = "0191baab-7179-75ec-a104-000000001000"
	exec(`INSERT INTO runs(run_id,workflow_id,summary,archive_sha256,archive_size,archive_after)
 VALUES($1,$2,$3,decode(repeat('00',32),'hex'),1,NULL)`, succeeded, workflow, summary(v1.Status_STATUS_SUCCEEDED, timestamppb.New(endedAt)))
	const cancelled = "0191baab-7179-75ec-a104-000000001001"
	exec("INSERT INTO runs(run_id,workflow_id,state,summary) VALUES($1,$2,$3,$4)", cancelled, workflow, []byte("{}"), summary(v1.Status_STATUS_CANCELLED, nil))

	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	verify := func() {
		t.Helper()
		var unfinished int
		if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM runs WHERE workflow_id=$1 AND finished_at IS NULL", workflow).Scan(&unfinished); err != nil {
			t.Fatal(err)
		}
		if unfinished != finishedRunsBatchSize {
			t.Fatalf("unfinished runs = %d, want %d", unfinished, finishedRunsBatchSize)
		}
		var successAt, cancelledAt time.Time
		if err := d.Pool.QueryRow(ctx, `SELECT s.finished_at,c.finished_at FROM runs s,runs c
 WHERE s.run_id=$1 AND c.run_id=$2`, succeeded, cancelled).Scan(&successAt, &cancelledAt); err != nil {
			t.Fatal(err)
		}
		if !successAt.Equal(endedAt) || !cancelledAt.After(endedAt) {
			t.Fatalf("unexpected backfill times: succeeded %v, cancelled %v", successAt, cancelledAt)
		}
	}
	verify()
	if err := d.ReconcileFinishedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	verify()
}
