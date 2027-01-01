// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func failingAccountsOrigin(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"access_token":"machine","token_type":"Bearer","expires_in":3600}`)
	})
	path := accountsv1connect.ProductAccessServiceCheckProductAccessProcedure
	mux.Handle(path, connect.NewUnaryHandler(path, func(context.Context, *connect.Request[accounts.CheckProductAccessRequest]) (*connect.Response[accounts.CheckProductAccessResponse], error) {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("fixture-private-accounts-detail"))
	}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server.URL
}

func workerFailureEvent(line string, scheduler bool) map[string]any {
	var event struct {
		Fields map[string]any `json:"fields"`
	}
	if json.Unmarshal([]byte(line), &event) != nil || event.Fields["message"] != "sandflow_worker_failed" {
		return nil
	}
	if event.Fields["scheduler"] != scheduler {
		return nil
	}
	return event.Fields
}

func waitForWorkerFailure(t *testing.T, output *lockedBuffer, scheduler bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(output.String(), "\n") {
			if fields := workerFailureEvent(line, scheduler); fields != nil {
				return fields
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("missing worker failure event (%d bytes)", len(output.String()))
	return nil
}

func TestWorkerFailureLogIdentifiesClaimedRun(t *testing.T) {
	t.Parallel()
	if os.Getenv("SANDFLOW_TEST_WORKER") == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	ctx := t.Context()
	store := database(t)
	var runID string
	if err := store.InTx(ctx, func(tx pgx.Tx) error {
		w := validDefinition(t)
		w.WorkflowId = id(t)
		definition, err := proto.Marshal(w)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO workflows(workflow_id,owner_id,definition,next_trigger,membership_id) VALUES($1,$2,$3,NULL,$4)",
			w.WorkflowId, "owner", definition, id(t)); err != nil {
			return err
		}
		r, err := start(ctx, tx, w, id(t), "", "", time.Now().UTC().Add(-time.Minute))
		if err != nil {
			return err
		}
		runID = r.RunId
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var output lockedBuffer
	stop := startWorkerProcess(t, ctx, store, failingAccountsOrigin(t), &output)
	defer stop()
	fields := waitForWorkerFailure(t, &output, false)
	stop()
	if fields["run_id"] != runID || fields["stage"] != "authorize" {
		t.Fatalf("unexpected worker failure fields: %v", fields)
	}
	if strings.Contains(output.String(), "fixture-private") {
		t.Fatal("worker failure log contains upstream error text")
	}
	var deferred bool
	if err := store.Pool.QueryRow(ctx, "SELECT due_at>now() AND lease_id IS NULL AND lease_until IS NULL FROM runs WHERE run_id=$1", runID).Scan(&deferred); err != nil {
		t.Fatal(err)
	}
	if !deferred {
		t.Fatal("failed authorization did not defer the run")
	}
}

func TestWorkerFailureLogIdentifiesScheduledWorkflow(t *testing.T) {
	t.Parallel()
	if os.Getenv("SANDFLOW_TEST_WORKER") == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	ctx := t.Context()
	store := database(t)
	w := validDefinition(t)
	w.WorkflowId = id(t)
	definition, err := proto.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Pool.Exec(ctx, "INSERT INTO workflows(workflow_id,owner_id,definition,next_trigger,membership_id) VALUES($1,$2,$3,now()-interval '1 minute',$4)",
		w.WorkflowId, "owner", definition, id(t)); err != nil {
		t.Fatal(err)
	}
	var output lockedBuffer
	stop := startWorkerProcess(t, ctx, store, failingAccountsOrigin(t), &output)
	defer stop()
	fields := waitForWorkerFailure(t, &output, true)
	stop()
	if fields["workflow_id"] != w.WorkflowId || fields["stage"] != "authorize" {
		t.Fatalf("unexpected worker failure fields: %v", fields)
	}
	if strings.Contains(output.String(), "fixture-private") {
		t.Fatal("worker failure log contains upstream error text")
	}
	var runs int
	var deferred bool
	if err := store.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM runs WHERE workflow_id=$1), (SELECT next_trigger>now() FROM workflows WHERE workflow_id=$1)",
		w.WorkflowId).Scan(&runs, &deferred); err != nil {
		t.Fatal(err)
	}
	if runs != 0 || !deferred {
		t.Fatalf("failed authorization changed scheduling: runs=%d deferred=%v", runs, deferred)
	}
}
