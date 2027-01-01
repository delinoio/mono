// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
)

func startWorkerProcess(t *testing.T, ctx context.Context, store *db.DB, origin string, output io.Writer) func() {
	t.Helper()
	worker := os.Getenv("SANDFLOW_TEST_WORKER")
	if worker == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	cmd := exec.CommandContext(ctx, worker)
	cmd.Env = []string{
		"DATABASE_URL=" + store.Pool.Config().ConnConfig.ConnString(),
		"LOGTO_M2M_CLIENT_ID=client",
		"LOGTO_M2M_CLIENT_SECRET=fixture",
		"LOGTO_TOKEN_ENDPOINT=" + origin + "/token",
		"ACCOUNTS_API_URL=" + origin,
		"SANDRUN_API_URL=" + origin,
		"SANDCREW_API_URL=" + origin,
	}
	if output == nil {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	} else {
		cmd.Stdout, cmd.Stderr = output, output
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	t.Cleanup(stop)
	return stop
}

func unknownAllowDelegation() []byte {
	field := protowire.AppendTag(nil, 12, protowire.BytesType)
	return protowire.AppendVarint(field, 0)
}

func TestScheduledWorkflowDropsUnknownDefinitionFields(t *testing.T) {
	t.Parallel()
	if os.Getenv("SANDFLOW_TEST_WORKER") == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	ctx := t.Context()
	store := database(t)
	f := &fixture{t: t, member: id(t)}
	origin := f.origin()
	service := &Service{DB: store, Archive: new(archiveFixture), Access: &directoryFixture{member: f.member, organization: actor.OrganizationID}}
	c := client(t, service)
	workflow := validDefinition(t)
	workflow.ProtoReflect().SetUnknown(unknownAllowDelegation())
	saved, err := c.SaveWorkflow(ctx, request(&v1.SaveWorkflowRequest{Workflow: workflow}))
	if err != nil {
		t.Fatal(err)
	}
	workflowID := saved.Msg.Workflow.WorkflowId
	if len(saved.Msg.Workflow.ProtoReflect().GetUnknown()) != 0 {
		t.Fatal("saved workflow kept unknown fields")
	}
	var raw []byte
	if err := store.Pool.QueryRow(ctx, "SELECT definition FROM workflows WHERE workflow_id=$1", workflowID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	stored := new(v1.Workflow)
	if err := proto.Unmarshal(raw, stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.ProtoReflect().GetUnknown()) != 0 {
		t.Fatal("stored definition kept unknown fields")
	}
	if _, err := store.Pool.Exec(ctx, "UPDATE workflows SET next_trigger=now()-interval '1 minute' WHERE workflow_id=$1", workflowID); err != nil {
		t.Fatal(err)
	}
	stop := startWorkerProcess(t, ctx, store, origin, nil)
	defer stop()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		var count int
		if err := store.Pool.QueryRow(ctx, "SELECT count(*) FROM runs WHERE workflow_id=$1", workflowID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count > 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("scheduled definition did not start a run")
}

func TestUndecodableWorkflowDefinitionDoesNotDelayOtherSchedules(t *testing.T) {
	t.Parallel()
	if os.Getenv("SANDFLOW_TEST_WORKER") == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	ctx := t.Context()
	store := database(t)
	f := &fixture{t: t, member: id(t)}
	origin := f.origin()
	service := &Service{DB: store, Archive: new(archiveFixture), Access: &directoryFixture{member: f.member, organization: actor.OrganizationID}}
	c := client(t, service)
	saved, err := c.SaveWorkflow(ctx, request(&v1.SaveWorkflowRequest{Workflow: validDefinition(t)}))
	if err != nil {
		t.Fatal(err)
	}
	validID := saved.Msg.Workflow.WorkflowId
	if _, err := store.Pool.Exec(ctx, "UPDATE workflows SET next_trigger=now()-interval '1 hour' WHERE workflow_id=$1", validID); err != nil {
		t.Fatal(err)
	}
	badID := id(t)
	bad, err := proto.Marshal(validDefinition(t))
	if err != nil {
		t.Fatal(err)
	}
	bad = protowire.AppendTag(bad, 12, protowire.BytesType)
	bad = protowire.AppendVarint(bad, 0)
	if _, err := store.Pool.Exec(ctx, "INSERT INTO workflows (workflow_id,owner_id,definition,next_trigger,membership_id) VALUES($1,$2,$3,now()-interval '2 hours',$4)", badID, "owner", bad, f.member); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	stop := startWorkerProcess(t, ctx, store, origin, &output)
	deferred := false
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		var validRuns int
		var badDeferred bool
		if err := store.Pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM runs WHERE workflow_id=$1),
			(SELECT next_trigger>now() AND next_trigger<=now()+interval '2 minutes' FROM workflows WHERE workflow_id=$2)`, validID, badID).Scan(&validRuns, &badDeferred); err != nil {
			t.Fatal(err)
		}
		if validRuns > 0 && badDeferred {
			deferred = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	if !deferred {
		t.Fatal("valid workflow did not start while undecodable workflow was due")
	}
	var validRuns, badRuns int
	if err := store.Pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM runs WHERE workflow_id=$1),
		(SELECT count(*) FROM runs WHERE workflow_id=$2)`, validID, badID).Scan(&validRuns, &badRuns); err != nil {
		t.Fatal(err)
	}
	if validRuns == 0 || badRuns != 0 {
		t.Fatalf("unexpected scheduled runs: valid=%d bad=%d", validRuns, badRuns)
	}
	logged := false
	for _, line := range strings.Split(output.String(), "\n") {
		var event struct {
			Level  string         `json:"level"`
			Fields map[string]any `json:"fields"`
		}
		if json.Unmarshal([]byte(line), &event) != nil || event.Fields["message"] != "sandflow_workflow_undecodable" {
			continue
		}
		logged = true
		if event.Fields["workflow_id"] != badID {
			t.Fatalf("undecodable workflow log has workflow_id %v, want %s", event.Fields["workflow_id"], badID)
		}
	}
	if !logged {
		t.Fatalf("missing undecodable workflow log (%d bytes)", output.Len())
	}
}
