# SandFlow TypeScript SDK

## Scope

`packages/sandflow-sdk/workflow.d.ts` declares the authoring API.
`servers/sandflow-api/worker/src/replay.rs` embeds the SDK runtime from `servers/sandflow-api/internal/sje/runtime.ts`, prepares one TypeScript module and validates the resulting operation journal.
The [executor](servers-sandflow-executor.md) runs that module in SandRun.

## Runtime and Language

The guest runs `/usr/local/bin/sje run /tmp/workflow.ts`. SJE strips TypeScript types without checking them.
Use a single module starting with an async default export. The SDK supplies globals, so the author needs no imports or dependencies.
Use plain promises and `async` / `await`. Do not read the clock, draw random numbers, import modules or assume Node.js globals.

## Users and Operators

Workflow owners supply source code, JSON input and answers to approvals.
Operators supply a Linux runner profile with the [OwnSand guest image](cmds-ownsand-agent-foundation.md#images) or a compatible SJE installation.

## Interfaces and Contracts

```ts
export default async function workflow(input: { branch: string }) {
  const files = await command("List", ["ls", "-la"])
  const reviews = await Promise.all([
    agent("Review files", JSON.stringify(files), { group: "Review" }),
    agent("Review branch", input.branch, { group: "Review" }),
  ])
  return reviews
}
```

Each call to `command`, `agent`, `approval`, `sleep` or `waitForEvent` emits one operation.
Calls made together before a suspension form a parallel batch. Wait for every outstanding operation before returning.
The optional `parent` refers to a previous one-based invocation ordinal. `group` labels related steps.
The default number of automatic retries is zero. Set `retries` to at most ten.
A run can issue 1,024 operations in batches of up to 128. Names, group labels and event names are at most 256 UTF-8 bytes each.
An operation payload can contain up to 256 KiB of JSON as emitted by the workflow. Use nonnegative whole milliseconds for a sleep of up to 365 days.
The executor accepts up to 4 MiB of output per SJE invocation, including the replayed operations.
A successful command returns `stdout`, `stderr` and `exitCode`. An agent returns `sessionId` and `text`.
An approval returns a boolean. An event returns the owner's JSON value. A sleep returns `null`.

## Storage

The [engine](servers-sandflow-engine.md) stores the workflow version, input and ordered operations with their results.
SJE does not expose a cross-process heap snapshot for this runner. Start a fresh process for each turn and replay the saved results in invocation order.
The journal holds only completed results and batch boundaries. A pending or failed attempt suspends replay until it completes or the owner resolves it. Wait for every operation in a replayed batch before resolving that batch's promises.
This preserves invocation order when separate branches reach their first operation after different numbers of microtasks.
Never send a recorded operation for dispatch during replay.
Validate the full prefix, including payloads and options, before accepting any new operation.
For dispatch and replay, SandFlow replaces unpaired UTF-16 surrogates in operation names, group labels and payloads with `U+FFFD`.
If the workflow changes a call, skips a recorded operation, fails or stops without progress, pause the controller for owner intervention.
This replay contract requires deterministic code. It does not provide exactly-once effects in downstream services.

## Security

Run owner code only in the dedicated SandRun guest. Never pass access tokens, service credentials or host paths into the module.
Treat every output line as untrusted. Accept only bounded SDK operations and one terminal value.
The engine and executor enforce authorization independently. Replay result comparison protects against workflow drift and cannot constrain a hostile guest to honest execution.

## Logging

Return fixed errors and operation ordinals. Keep all source, input, results and guest output out of server logs.

## Build and Test

Run `cargo test --locked -p sandflow-worker` to validate the journal and replay. To test the embedded runtime with trusted fixtures, set `SANDFLOW_TEST_SJE` to the absolute path to the pinned CLI and run `go test ./servers/sandflow-api/internal/sje`.
The production service has no local execution path.
Test repeated names, parallel groups, rejection, malformed data and replay after a process restart.

## Dependencies and Integrations

The [Linux image](cmds-ownsand-agent-foundation.md#images) builds SJE from revision `e175c4254beacec3682b57f94cbbbc8304251822` with its upstream lockfile.
The SDK uses the CLI, with no changes to SJE. Revisit the replay protocol when SJE supports durable snapshots.
Compare an uninterrupted run with a run restored at each suspension before changing the persistence format.

## Change Triggers

Change the SDK, engine, executor, console and their contracts together when operations, replay or authorization change.
Verify the fixtures against any new SJE version before updating the guest image.

## References

- [SandFlow](project-sandflow.md)
- [Repository defaults](repository-defaults.md)
- [SandRun](project-sandrun.md)
