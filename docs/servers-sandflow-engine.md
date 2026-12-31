# SandFlow workflow engine

## Scope

`servers/sandflow-api/worker/` owns scheduled starts, run leases, durable turns, replay, recovery and manager decisions. The API owns authorization, manual and event starts, owner interventions and history queries. Both use the same PostgreSQL tables.

## Runtime and Language

The Rust worker advances runs. The Go package in `internal/engine/` creates runs and applies owner interventions. Integration tests run the Rust worker against the API database to check lease recovery, scheduled starts and memory publication. Only an isolated SJE worker in an OwnSand or SandRun sandbox evaluates TypeScript. An owner can instead define a natural-language goal and constraints for a SandCrew manager.

## Users and Operators

The workflow owner starts runs, inspects attempts, supplies events, answers approvals, retries paused work and cancels runs. A worker advances a run while the owner is offline.

## Interfaces and Contracts

- The service starts a run with a definition, input, a copy of the workflow memory and a UUID v7. A run keeps that definition even after edits. Manual, scheduled and event starts use the same engine.
- One advancement prepares work or polls at most eight outstanding attempts in parallel. The caller saves each successful advancement before starting another. An attempt ID is a UUID v7 allocated and saved before dispatch. A retried delivery after worker loss uses the same ID and saved continuation. A new attempt of a failed step receives a new ID. A controller emits up to 128 operations in a batch and 4,096 operations per run. Replay settles each batch together. The display name has no identity semantics.
- Workers advance `running` runs immediately. A `waiting` run has a wake time for a poll or timer, or none when only user input can advance it. An approval needs the owner's decision and an event needs JSON for the matching step ID or a named SendEvent delivery to current waiters. A rejection returns a negative decision. Sleep times are absolute once scheduled. Cancel stops future dispatch and preserves the history of submitted operations. Cancellation cannot undo external effects.
- A failed attempt pauses the run by default. Explicit retries are bounded to ten per step. They never repeat successful siblings. An owner can retry a paused step. After verifying the effect of a failed command or agent, the owner can resolve it with a replacement result of at most 64 KiB. A command result has a zero `exitCode` and string `stdout` and `stderr`. An agent result has nonempty `text` and an empty `sessionId`. The history marks the new attempt as manual, retains the failure and replays the replacement without another dispatch. A controller error, malformed response or replay mismatch pauses its own controller step. The owner cannot supply a controller decision. A terminal run accepts no further signals.
- Every completed batch feeds a new controller turn. TypeScript runs replay the pinned source and input with an ordered record of previously emitted operations and their results. SJE must match each recorded operation before emitting new work. Replay is required until SJE supports cross-process heap snapshots. Keep user scripts deterministic between operations. The engine saves step results, not VM memory. Each new operation has a one-based ordinal, a display name, a kind, an optional earlier parent ordinal, a parallel group label and a retry budget.
- Goal runs open a fresh read-only manager session. Subsequent turns in that run continue the same session with evidence for every step in the latest batch. The 128 KiB evidence budget includes serialized step names and result previews. The evidence list is always an array, including when it is empty. Each result has a limit of 16 KiB after serialization. Reserve space for every result in the latest batch and share unused space among the larger results. Use a marked preview when a result exceeds its share. If names alone use too much of the budget, the prompt shortens those names and marks them. When the prompt budget requires earlier results to be left out of a fresh session, the prompt reports their omitted count. The manager can finish or propose a batch of agent, command, sleep, approval and event steps as JSON. A failed manager retry starts a clean session with prior results. A proposed command or agent batch waits for an explicit approval unless the owner authorized unattended delegation in the definition. A rejection is returned to the manager and skips that batch. Only a completed manager response can propose a nonempty Markdown replacement up to 64 KiB. Only the owner can delete the memory history. The service checks for concurrent edits before applying it.

TypeScript operations include all [resource handles](packages-sandflow-sdk.md#resource-handles). The validator checks the complete nested payload, invocation ordinal, options and batch before dispatch. Manager proposals retain their original five kinds and cannot supply structured agent options. A client may replay a submission or reconnect a watch without creating a controller turn.

## Storage

The Go API and Rust engine share the execution JSON format in `worker/testdata/continuation.txt`. Keep the Go field names, UTC timestamps, opaque continuation data and numeric precision. A missing result and a result of JSON `null` are distinct. A command or agent attempt without an executor result fails and incurs no charge.

The server stores run state as JSON, including step and attempt IDs, timestamps, opaque continuation data, device and session references, results and decision records. The API moves the complete JSON of succeeded and cancelled runs to the [private R2 archive](servers-sandflow-api-foundation.md#completed-run-histories). The worker always recovers resumable runs from Postgres. Explicit OwnSand resources survive controller turns until released or expired. Other delegated files follow SandRun and SandCrew session lifetimes. A subsequent run receives workflow memory only. A step that needs to keep work outside a session must explicitly export it to storage the owner controls.

## Security

The executor receives credentials from the service independently of operation payloads. The engine never executes code on the server. A manager may request a fixed set of operation kinds and cannot issue owner interventions or change the workflow's permissions. Never include credentials in workflow input, memory or step payloads. Polling and restart use the same attempt identity. Callers must design external effects for retries when a downstream system cannot guarantee exactly-once delivery.

## Logging

Structured events identify the run, step, attempt and kind. Logs exclude payloads, input, output, prompt text, memory, remote errors and continuation data.

## Build and Test

Run `cargo test --locked -p sandflow-worker`, `go test ./servers/sandflow-api/internal/api` and `go test -race ./servers/sandflow-api/internal/engine`. Cover round trips through JSON, replay, parallel groups, failure and retry, sleeps, signals, cancellation, owner approvals and the manager protocol.

## Dependencies and Integrations

The Rust worker uses the public OwnSand, SandRun and SandCrew services and the SJE replay protocol. The API uses `go/uuidv7` and the worker uses `Uuid::now_v7`.

## Change Triggers

Update this contract, the service contract and the console when step kinds, intervention rules, replay semantics, state fields or manager permissions change.

## References

- [SandFlow](project-sandflow.md)
- [SandRun](servers-sandrun-api-foundation.md)
- [SandCrew](servers-sandcrew-api-foundation.md)
- [Repository defaults](repository-defaults.md)

## Execution billing

Count only the [billable operations](servers-sandflow-api-foundation.md#execution-billing) that finish their logical step successfully. The count belongs to the current turn. Never recount recorded successes, manual resolutions or pending polls. A stale lease cannot commit a charge.
