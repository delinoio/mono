// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
)

func TestArchiveStorage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := database(t)
	obj := &archiveFixture{loseReply: true}
	member, org, other := id(t), id(t), id(t)
	s := &Service{DB: d, Archive: obj, Access: &directoryFixture{member: member, organization: org}}
	insert := func(organization string, status v1.Status, archived bool) {
		t.Helper()
		workflow, run := id(t), id(t)
		if _, err := d.Pool.Exec(ctx, "INSERT INTO workflows(workflow_id,owner_id,definition,membership_id) VALUES($1,'owner','',$2)", workflow, member); err != nil {
			t.Fatal(err)
		}
		raw, err := proto.Marshal(&v1.Run{RunId: run, WorkflowId: workflow, OrganizationId: organization, Status: status})
		if err != nil {
			t.Fatal(err)
		}
		if archived {
			_, err = d.Pool.Exec(ctx, `INSERT INTO runs(run_id,workflow_id,summary,archive_sha256,archive_size,archive_after,archive_organization_id)
 VALUES($1,$2,$3,$4,1048576,NULL,$5)`, run, workflow, raw, make([]byte, 32), organization)
		} else {
			_, err = d.Pool.Exec(ctx, "INSERT INTO runs(run_id,workflow_id,summary,state) VALUES($1,$2,$3,$4)", run, workflow, raw, []byte("run"))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(org, v1.Status_STATUS_SUCCEEDED, false)
	if err := s.archiveNext(ctx); err == nil {
		t.Fatal("expected ambiguous upload")
	}
	if err := s.sampleArchives(ctx); err != nil {
		t.Fatal(err)
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM product_usage").Scan(&n); err != nil || n != want {
			t.Fatalf("got %d rows, want %d: %v", n, want, err)
		}
	}
	count(0)
	if _, err := d.Pool.Exec(ctx, "UPDATE runs SET archive_after=now()"); err != nil {
		t.Fatal(err)
	}
	obj.loseReply = false
	if err := s.archiveNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.archiveNext(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("archived twice", err)
	}
	// Each verified archive carries the organization pinned at run start.
	insert(org, v1.Status_STATUS_CANCELLED, true)
	insert(org, v1.Status_STATUS_SUCCEEDED, true)
	insert(other, v1.Status_STATUS_SUCCEEDED, true)
	insert(org, v1.Status_STATUS_PAUSED, false)
	// A summary alone cannot identify a payer for the meter.
	unassigned := id(t)
	insert(unassigned, v1.Status_STATUS_SUCCEEDED, true)
	if tag, err := d.Pool.Exec(ctx, "UPDATE runs SET archive_organization_id=NULL WHERE archive_organization_id=$1", unassigned); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("could not clear archive payer: %v", err)
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE archive_sample SET window_start=now()-interval '10 minutes'"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.sampleArchives(ctx); err != nil {
			t.Fatal(err)
		}
	}
	count(2)
	for key, size := range map[string]int64{org: 2*(1<<20) + 3, other: 1 << 20} {
		var qty, cost int64
		if err := d.Pool.QueryRow(ctx, "SELECT quantity,amount_usd_micros FROM product_usage WHERE organization_id=$1 AND meter=$2", key, int32(accounts.Meter_METER_SANDFLOW_R2_STORAGE)).Scan(&qty, &cost); err != nil || qty != size*300 || cost != 1 {
			t.Fatalf("usage %d, cost %d: %v", qty, cost, err)
		}
	}
}
