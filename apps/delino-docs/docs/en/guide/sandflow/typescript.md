# TypeScript workflows

Choose TypeScript in the editor and select a Linux dev session profile. Its image must have SJE, the engine that runs the workflow code, at `/usr/local/bin/sje`. Use one module that starts with an async default export. Only comments can come before it, so put types and helper functions after it. The runner supplies the functions directly and strips types without checking them. Do not import packages or rely on Node.js globals.

## Ask before running commands

Save this workflow and start it with `{"label":"test runner"}`. Reject the approval to test the exit path. Approve it on a second run to see two steps in the same group.

```ts
export default async function workflow(input: { label: string }) {
  const allowed = await approval("Inspect", `Read system details for ${input.label}?`);
  if (!allowed) return { skipped: true };
  const [system, cpu] = await Promise.all([
    command("System", ["uname", "-s"], { group: "Host" }),
    command("Architecture", ["uname", "-m"], { group: "Host" }),
  ]);
  return { system: system.stdout, cpu: cpu.stdout };
}
```

Each command runs in a disposable session. Pass results explicitly instead of expecting the next command to find a file on the same disk.

## Function reference

- `command(name, argv)` returns `exitCode`, `stdout` and `stderr`. Pass the executable first.
- `agent(name, prompt)` returns `text` and a SandCrew `sessionId`.
- `approval(name, prompt)` returns `true` or `false`. Handle both results.
- `sleep(ms)` returns `null` after the delay. Specify 0 to 365 days in whole milliseconds.
- `waitForEvent(event)` returns the JSON that the owner supplies to the waiting step.

Every call accepts a final options object. `group` labels related steps. `parent` is the one-based number of an earlier call. `retries` allows 0 to 10 additional attempts, default 0. Use retries only when repeating the work is safe.

Use `await` for every operation. Calls issued together form a batch of up to 128 operations. A run allows 1,024 operations. Step names, groups and event labels allow 256 UTF-8 bytes each. Each operation payload allows 256 KiB of JSON. Keep each script invocation within 30 seconds and 4 MiB of output, including replayed operations.

During [recovery](/guide/sandflow/runs), SandFlow runs the same code against saved results. Never use the clock or random numbers to choose the next call. A different sequence pauses the run.
