// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

type archiveFixture struct {
	key       string
	data      []byte
	loseReply bool
	reads     int
}

func (a *archiveFixture) Put(_ context.Context, key string, state []byte) error {
	if a.key != "" && (a.key != key || !bytes.Equal(a.data, state)) {
		return errors.New("changed retry")
	}
	a.key, a.data = key, bytes.Clone(state)
	if a.loseReply {
		return errors.New("lost reply")
	}
	return nil
}

func (a *archiveFixture) Get(_ context.Context, key string, size int) ([]byte, error) {
	a.reads++
	if a.key != key || size != len(a.data) {
		return nil, errors.New("missing archive")
	}
	return a.data, nil
}

func TestRunArchive(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	archive := &archiveFixture{loseReply: true}
	s := &legacyWorker{Service: &Service{DB: database(t), Archive: archive}, Executor: func(string, *v1.Workflow) engine.Executor {
		return manager(`{"done":true,"output":"ready"}`)
	}}
	c := client(t, s.Service)
	w := create(t, c)
	delivery := &v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t), InputJson: `{"n":9007199254740993}`}
	started, err := c.StartRun(ctx, request(delivery))
	if err != nil {
		t.Fatal(err)
	}
	get := &v1.GetRunRequest{RunId: started.Msg.Run.RunId}
	if err := s.archiveNext(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("archived active run: %v", err)
	}
	if err := s.advance(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.archiveNext(ctx); err == nil || archive.key == "" {
		t.Fatalf("expected ambiguous upload: %v", err)
	}
	before, err := c.GetRun(ctx, request(get))
	if err != nil || before.Msg.Run.Status != v1.Status_STATUS_SUCCEEDED || archive.reads != 0 {
		t.Fatalf("lost inline history: %v", err)
	}
	checkRunIDCase := func(storage string) {
		t.Helper()
		id := get.RunId
		for _, variant := range []string{strings.ToUpper(id), strings.ToUpper(id[:18]) + id[18:]} {
			got, err := c.GetRun(ctx, request(&v1.GetRunRequest{RunId: variant}))
			if err != nil || !proto.Equal(before.Msg.Run, got.Msg.Run) {
				t.Errorf("%s history for %q: %v", storage, variant, err)
			}
		}
	}
	checkRunIDCase("inline")
	if err := s.archiveNext(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("ignored retry time: %v", err)
	}
	if _, err := s.DB.Pool.Exec(ctx, "UPDATE runs SET archive_after=now()"); err != nil {
		t.Fatal(err)
	}
	archive.loseReply = false
	restarted := &Service{DB: s.DB, Archive: archive}
	if err := restarted.archiveNext(ctx); err != nil {
		t.Fatal(err)
	}
	var archived bool
	if err := s.DB.Pool.QueryRow(ctx, "SELECT state IS NULL AND archive_after IS NULL AND archive_size=$1 FROM runs", len(archive.data)).Scan(&archived); err != nil || !archived {
		t.Fatalf("did not release inline state: %v", err)
	}
	after, err := c.GetRun(ctx, request(get))
	if err != nil || !proto.Equal(before.Msg.Run, after.Msg.Run) {
		t.Fatalf("changed history: %v", err)
	}
	checkRunIDCase("archived")
	repeated, err := c.StartRun(ctx, request(delivery))
	if err != nil || !proto.Equal(before.Msg.Run, repeated.Msg.Run) {
		t.Fatalf("changed redelivery: %v", err)
	}
	reads := archive.reads
	other := request(get)
	other.Header().Set("Authorization", "Bearer other")
	if _, err := c.GetRun(ctx, other); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("other owner: %v", err)
	}
	if _, err := c.Intervene(ctx, request(&v1.InterveneRequest{RunId: get.RunId, Action: v1.Action_ACTION_CANCEL})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("changed archived run: %v", err)
	}
	delivery.InputJson = "null"
	if _, err := c.StartRun(ctx, request(delivery)); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("accepted conflicting request: %v", err)
	}
	list, err := c.ListRuns(ctx, request(&v1.ListRunsRequest{WorkflowId: w.WorkflowId}))
	if err != nil || len(list.Msg.Runs) != 1 || list.Msg.Runs[0].RunId != get.RunId || reads != archive.reads {
		t.Fatalf("unexpected archive access or missing summary: %v", err)
	}
	archive.data[0] ^= 1
	if _, err := c.GetRun(ctx, request(get)); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("returned corrupt archive: %v", err)
	}
}

func TestWaitingRunArchivedOnlyAfterCancellation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	archive := new(archiveFixture)
	s := &legacyWorker{Service: &Service{DB: database(t), Archive: archive}, Executor: func(string, *v1.Workflow) engine.Executor {
		return manager(`{"steps":[{"kind":"approval","name":"Deploy","payload":{"prompt":"Proceed?"}}]}`)
	}}
	c := client(t, s.Service)
	w := create(t, c)
	started, err := c.StartRun(ctx, request(&v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t)}))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.advance(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.archiveNext(ctx); err != nil || archive.key != "" {
		t.Fatalf("archived waiting run: %v", err)
	}
	if err := s.archiveNext(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("waiting run stayed queued: %v", err)
	}
	runID := started.Msg.Run.RunId
	cancelled, err := c.Intervene(ctx, request(&v1.InterveneRequest{RunId: runID, Action: v1.Action_ACTION_CANCEL}))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.archiveNext(ctx); err != nil || archive.key == "" {
		t.Fatalf("did not archive cancellation: %v", err)
	}
	got, err := c.GetRun(ctx, request(&v1.GetRunRequest{RunId: runID}))
	if err != nil || !proto.Equal(cancelled.Msg.Run, got.Msg.Run) {
		t.Fatalf("lost cancellation: %v", err)
	}
}
