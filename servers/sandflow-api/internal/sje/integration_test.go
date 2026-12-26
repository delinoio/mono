// SPDX-License-Identifier: FSL-1.1-ALv2

package sje_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
	"github.com/delinoio/mono/servers/sandflow-api/internal/sje"
)

// Run only the trusted fixtures below. Production workflows go through the
// executor, which starts a disposable SandRun guest for each evaluation.
type cli struct {
	bin, path string
	commands  atomic.Int32
}

func newCLI(t *testing.T) *cli {
	t.Helper()
	bin := os.Getenv("SANDFLOW_TEST_SJE")
	if bin == "" {
		t.Skip("set SANDFLOW_TEST_SJE to test against the guest SJE version")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("SANDFLOW_TEST_SJE must be absolute")
	}
	return &cli{bin: bin, path: filepath.Join(t.TempDir(), "workflow.ts")}
}

func (c *cli) run(ctx context.Context, req sje.Request) (sje.Result, error) {
	source, err := sje.Program(req)
	if err != nil {
		return sje.Result{}, err
	}
	if err = os.WriteFile(c.path, source, 0600); err != nil {
		return sje.Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stdout, err := exec.CommandContext(ctx, c.bin, "run", c.path).CombinedOutput()
	if err != nil {
		return sje.Result{}, fmt.Errorf("SJE exited: %w: %s", err, stdout)
	}
	return sje.Decode(req, stdout)
}

func (c *cli) Execute(ctx context.Context, req engine.Request) (engine.Response, error) {
	switch req.Kind {
	case engine.KindScript:
		var request sje.Request
		if err := json.Unmarshal(req.Payload, &request); err != nil {
			return engine.Response{}, err
		}
		result, err := c.run(ctx, request)
		if err != nil {
			return engine.Response{}, err
		}
		data, err := json.Marshal(result)
		return engine.Response{Output: data}, err
	case engine.KindCommand:
		c.commands.Add(1)
		return engine.Response{Output: json.RawMessage(`{"stdout":"checked"}`)}, nil
	default:
		return engine.Response{}, errors.New("unexpected operation")
	}
}

func TestSJEParallelReplayAcrossRestarts(t *testing.T) {
	c := newCLI(t)
	// The second branch starts after the first branch would normally resume
	// on a cache hit. The SDK must preserve the original invocation order.
	def := engine.Definition{Mode: engine.ModeTypeScript, Source: `export default async function workflow(){
  return Promise.all([
   (async()=>{ const r=await command("Check",["ls"]); await sleep(1); return r.stdout })(),
   (async()=>{ await Promise.resolve(); await Promise.resolve(); await Promise.resolve(); return await command("Check",["pwd"]) })()
  ])
 }`}
	now := time.Now()
	run, err := engine.NewRun("run", "workflow", def, nil, "", now)
	if err != nil {
		t.Fatal(err)
	}
	for range 16 {
		if run.Status == engine.StatusSucceeded {
			break
		}
		if run.WakeAt != nil {
			now = *run.WakeAt
		}
		if err := run.Advance(t.Context(), c, now); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		run = new(engine.Run)
		if err = json.Unmarshal(raw, run); err != nil {
			t.Fatal(err)
		}
	}
	if run.Status != engine.StatusSucceeded || c.commands.Load() != 2 || string(run.Output) != `["checked",{"stdout":"checked"}]` {
		t.Fatalf("state=%s error=%s commands=%d output=%s", run.Status, run.Error, c.commands.Load(), run.Output)
	}
}

func fixture(t *testing.T, req sje.Request) (sje.Result, error) {
	t.Helper()
	return newCLI(t).run(t.Context(), req)
}

func TestSJEProcessRecovery(t *testing.T) {
	req := sje.Request{Source: `// fixture
    export default async function workflow(input: { path: string }) {
        const data = new Map()
        for(let i=0;i<2;i++) {
           const result = await command("Check",["ls", input.path],{retries:1})
           data.set(i,result.stdout)
        }
        const [review,allowed] = await Promise.all([
           agent("Review",data.get(1),{group:"Gate",parent:2}),
           approval("Accept","Ready?",{group:"Gate",parent:2})
        ])
        if(allowed) await sleep(10)
        const event = await waitForEvent("complete")
        return [data.get(0), review.text, allowed, event]
    }`, Input: json.RawMessage(`{"path":"\"\n'\u2028"}`)}
	for _, turn := range [][]string{
		{`{"stdout":"first"}`},
		{`{"stdout":"last"}`},
		{`{"text":"ok"}`, "true"},
		{"null"},
		{`{"key":"value"}`},
	} {
		r, err := fixture(t, req)
		if err != nil || r.Done || len(r.Steps) != len(turn) {
			t.Fatalf("turn after %d operations: %+v %v", len(req.History), r, err)
		}
		for i, s := range r.Steps {
			if s.Kind == "agent" && (s.Group != "Gate" || s.Parent != 2 || string(s.Payload) != `{"prompt":"last"}`) {
				t.Fatalf("%+v", s)
			}
			req.History = append(req.History, sje.Record{Step: s, Result: json.RawMessage(turn[i]), MoreInBatch: i+1 < len(turn)})
		}
		saved, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		req = sje.Request{}
		if err = json.Unmarshal(saved, &req); err != nil {
			t.Fatal(err)
		}
	}
	got, err := fixture(t, req)
	if err != nil || !got.Done || string(got.Output) != `["first","ok",true,{"key":"value"}]` {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestSJEFailure(t *testing.T) {
	const prefix = "export default async () => "
	req := sje.Request{Source: prefix + `{ try { await agent("Task", "Run") } catch (e) { return e } }`}
	first, err := fixture(t, req)
	if err != nil || len(first.Steps) != 1 {
		t.Fatalf("%+v %v", first, err)
	}
	req.History = []sje.Record{{Step: first.Steps[0], Failed: true, Result: json.RawMessage(`"denied"`)}}
	got, err := fixture(t, req)
	if err != nil || !got.Done || string(got.Output) != `"denied"` {
		t.Fatalf("%+v %v", got, err)
	}
	for _, src := range []string{`Date.now()`, `Math.random()`, `{agent("Task","Run");throw new Error("failed")}`, `{agent("Task","Run")}`} {
		if _, err = fixture(t, sje.Request{Source: prefix + src}); err == nil {
			t.Errorf("unexpected success for %s", src)
		}
	}
}
