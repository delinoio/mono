// SPDX-License-Identifier: FSL-1.1-ALv2

package sje

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

//go:embed runtime.ts
var runtime string

type outcome struct {
	Result any  `json:"result"`
	More   bool `json:"moreInBatch"`
}

type entry struct {
	Step struct {
		Ordinal           int
		Name, Kind, Group string
		Parent            int
		Payload           json.RawMessage
	}
	Output json.RawMessage
}

// Run only trusted fixtures. The Rust worker builds production modules and
// validates the complete journal before dispatch.
func evaluate(t *testing.T, workflow string, history []outcome) []entry {
	t.Helper()
	bin := os.Getenv("SANDFLOW_TEST_SJE")
	if bin == "" {
		t.Skip("set SANDFLOW_TEST_SJE to test against the guest SJE version")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("SANDFLOW_TEST_SJE must be absolute")
	}
	data, err := json.Marshal(map[string]any{"input": map[string]string{"path": "\"\n'\u2028"}, "history": history})
	if err != nil {
		t.Fatal(err)
	}
	source := "const __sandflowData = " + string(data) + ";\n" + runtime + "\n__sandflowRun(" + workflow + ");\n"
	path := filepath.Join(t.TempDir(), "workflow.ts")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "run", path).CombinedOutput()
	if err != nil {
		t.Fatalf("SJE exited: %v: %s", err, out)
	}
	var entries []entry
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSpace(line)
		if line == "failed" {
			return nil
		}
		raw, ok := strings.CutPrefix(line, "sandflow:")
		var event entry
		if !ok || json.Unmarshal([]byte(raw), &event) != nil {
			t.Fatalf("unexpected journal entry %q", line)
		}
		entries = append(entries, event)
	}
	if len(entries) == 0 {
		t.Fatal("missing journal")
	}
	return entries
}

func TestSJEParallelReplayAcrossRestarts(t *testing.T) {
	t.Parallel()
	const workflow = `async function workflow(){
  return Promise.all([
   (async()=>{ const r=await command("Check",["ls"]); await sleep(1); return r.stdout })(),
   (async()=>{ await Promise.resolve(); await Promise.resolve(); await Promise.resolve(); return await command("Check",["pwd"]) })()
  ])
 }`
	checked := map[string]string{"stdout": "checked"}
	history := []outcome{{checked, true}, {checked, false}, {nil, false}}
	for _, n := range []int{0, 2, 3} {
		entries := evaluate(t, workflow, history[:n])
		if len(entries) != map[int]int{0: 2, 2: 3, 3: 4}[n] {
			t.Fatalf("unexpected operations: %+v", entries)
		}
		if string(entries[0].Step.Payload) != `{"command":["ls"]}` || string(entries[1].Step.Payload) != `{"command":["pwd"]}` {
			t.Fatal("changed command order")
		}
		if n >= 2 && entries[2].Step.Kind != "sleep" {
			t.Fatal("missing delay after parallel branch")
		}
		if n == 3 && string(entries[3].Output) != `["checked",{"stdout":"checked"}]` {
			t.Fatalf("unexpected output: %+v", entries)
		}
	}
}

func TestSJEProcessRecovery(t *testing.T) {
	t.Parallel()
	const workflow = `async function workflow(input: { path: string }) {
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
    }`
	history := []outcome{}
	for _, batch := range [][]any{
		{map[string]string{"stdout": "first"}},
		{map[string]string{"stdout": "last"}},
		{map[string]string{"text": "ok"}, true},
		{nil},
		{map[string]string{"key": "value"}},
	} {
		entries := evaluate(t, workflow, history)
		if len(entries) != len(history)+len(batch) {
			t.Fatalf("turn after %d operations: %+v", len(history), entries)
		}
		for i, item := range entries[len(history):] {
			s := item.Step
			if s.Ordinal != len(history)+1 || s.Kind == "agent" && (s.Group != "Gate" || s.Parent != 2 || string(s.Payload) != `{"prompt":"last"}`) {
				t.Fatalf("unexpected step: %+v", s)
			}
			history = append(history, outcome{batch[i], i+1 < len(batch)})
		}
	}
	entries := evaluate(t, workflow, history)
	if len(entries) != len(history)+1 || string(entries[len(history)].Output) != `["first","ok",true,{"key":"value"}]` {
		t.Fatalf("unexpected result: %+v", entries)
	}
}

func TestSJEFailure(t *testing.T) {
	t.Parallel()
	for _, src := range []string{`Date.now()`, `Math.random()`, `{agent("Task","Run");throw new Error("failed")}`} {
		if entries := evaluate(t, "async () => "+src, []outcome{}); entries != nil {
			t.Fatalf("unexpected success for %s", src)
		}
	}
}

func TestSJEHandlesAndOptions(t *testing.T) {
	t.Parallel()
	entries := evaluate(t, `async function run() {
        await Promise.all([
            sand.devices(),sand.provision({baseImage:"linux"}),sand.exec("box",["echo"],{env:{K:"value"}},{group:"work"}),
            sand.readFile("box","/a"),sand.writeFile("box","/a","hello"),sand.snapshot("box"),
            sand.pause("box"),sand.resume("box"),sand.release("box"),
            crew.run({vendor:"openai_codex",prompt:"go"}),crew.attach("box",{prompt:"go"}),crew.send("session","more")
        ])
    }`, []outcome{})
	want := []string{"devices_list", "sandbox_provision", "sandbox_exec", "sandbox_read_file", "sandbox_write_file", "sandbox_snapshot", "sandbox_pause", "sandbox_resume", "sandbox_release", "agent", "agent", "crew_send"}
	if len(entries) != len(want) {
		t.Fatalf("journal length: %d", len(entries))
	}
	for i, kind := range want {
		if entries[i].Step.Ordinal != i+1 || entries[i].Step.Kind != kind {
			t.Fatalf("unexpected operation %d", i)
		}
	}
	if entries[2].Step.Group != "work" || !strings.Contains(string(entries[10].Step.Payload), `"existingSandboxId":"box"`) {
		t.Fatal("lost group or sandbox binding")
	}
}
