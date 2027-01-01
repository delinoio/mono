# SandFlow execution adapters

## Scope

`servers/sandflow-api/worker/src/` connects the workflow engine to the public OwnSand, SandCrew and SandRun APIs. The engine owns triggers, decisions, approvals, retries and the durable run ledger.

## Runtime and Language

The adapters run in the Rust worker. A disposable Linux guest runs SJE. An empty profile uses OwnSand directly. A supplied profile retains SandRun execution for scripts and commands. Workflow code never runs in the service.

## Users and Operators

A workflow owner selects an organization and optionally a Linux dev session profile. The profile must be eligible for SandCrew and its image must supply `/usr/local/bin/sje` for TypeScript. The owner or organization configures a vendor credential in SandCrew. Operators configure the three API origins and Logto machine credentials through Infisical.

The worker trims surrounding ASCII whitespace from `LOGTO_M2M_CLIENT_SECRET`. If the secret is unset or empty after trimming, the worker logs `sandflow_worker_stopped` and exits with status 1 before requesting a machine token.

## Interfaces and Contracts

- The service binds the authenticated owner, organization, runner profile and agent vendor to an executor for each workflow. A prompt, script or agent response cannot select another actor.
- A manager starts a fresh read-only SandCrew session per run. Its first prompt carries the goal, constraints and workflow memory. The engine sends subsequent decisions to that same session with the results of completed work. A failed manager can restart in a fresh session. A worker agent gets a separate session. Both use the attempt's UUID v7 as the SandCrew client request or message ID. Each poll reads a page of transcript events after its saved cursor. Only a completed turn with an end-of-turn stop reason can succeed. A manager must return a JSON decision for the engine to validate. A worker returns text and the session ID, which the owner can use to inspect the full conversation.
- With a runner profile, a command or SJE evaluation gets a disposable SandRun dev session. Persist the session identity before dispatch. Once the session is running, record a new UUID v7 for the exec before starting it. A continuation records the interruption count, attaches to the same exec and resumes at the saved byte offsets. A five-second stream poll can yield without an exit. Reattach after rotation or an interrupted stream. More than three consecutive early interruptions without output, a missing result or a gap in output fails the attempt. The adapter does not issue a replacement command. Send the attempt UUID v7 as the SandRun `client_request_id` on each creation poll, including after a worker restart. A lost response then resolves to the same session.
- TypeScript uses the [workflow SDK](packages-sandflow-sdk.md) replay protocol. Upload the generated module as a private file in the guest and run SJE with a 30-second guest timeout. The adapter limits SJE output to 4 MiB and command and agent output to 512 KiB each. Commands accept an argument array. A nonzero exit, signal, timeout or start failure preserves available output and fails the attempt. A terminal stream error, output gap or overflow preserves the stdout and stderr prefix up to the shared command limit. An unknown exit code is `null`. Record the result before deleting the disposable session.
- A queue wait or an unfinished turn is pending. A failure pauses the run unless the owner explicitly configured retries. Retrying after an unknown outcome can repeat external effects. Callers must make those effects idempotent.
- `CreateSession`, `SendMessage`, `GetSession`, `ListSessionEvents`, `CreateDevSession` and `GetDevSession` remain pending after transport errors, timeouts or the Connect codes `unavailable`, `deadline_exceeded`, `resource_exhausted` and `aborted`. The worker polls again after two seconds with the same attempt ID, request identity and saved cursor. These polls do not use the step's retry budget.
- The worker repeats a rate-limited exec start or attach in the same mode with the same exec ID without using the early-interruption budget. Once a start stream has delivered events, subsequent polls attach. A rate-limited script upload resumes with the same write ID and the last acknowledged byte offset before starting the script.
- Permission denials, missing resources, malformed or oversized responses, transcript gaps and unsuccessful turns fail the attempt. The client enforces its own response message limit separately from the server's `resource_exhausted` status. A `ListSessionEvents` transcript page can have up to 16 MiB, because SandCrew can end a page above 8 MiB. Every other execution service response can have up to 8 MiB.

### OwnSand and SandCrew handles

Set `OWNSAND_API_URL` to the control plane origin, defaulting to `https://ownsand.api.delino.io`. Use a Linux base image with 1 vCPU, 1,024 MiB, 16 GiB and a ten-minute idle TTL for disposable guests. Disable guest networking for SJE. The normal OwnSand scheduler matches warm capacity and queues for up to 15 minutes. Persist the attempt UUID as the creation key and poll the returned sandbox until running. Save the controller decision before requesting deletion.

For explicit provisioning, use the requested source, placement, resources, network, labels, priority and lifetimes. List devices through the paginated DeviceService. Pause, resume and release check the current state and wait for the requested state. While deletion is pending, release repeats `DeleteSandbox` on each poll. OwnSand shares an outstanding command and can dispatch a new one after an agent error. Save a creating snapshot's ID and poll it to readiness. CreateSnapshot has no delivery key. An ambiguous response pauses by default. A worker loss between creation and saving the ID or an explicit retry can duplicate a snapshot.

Before a relay call, persist each operation ID, authorization ID and independent random binding salt. Use [OwnSand relay grants](protos-ownsand-api-contract.md#relay-grants) with the request digest and sorted environment entries. Accept only the configured origin or the production relay for the production API. Resume interrupted reads and writes at recorded offsets. Attach to the same admitted exec and track both output offsets even after the retained prefix fills. Bound reads and combined command output to 512 KiB. File reads and explicit exec return a truncation flag. An explicit exec returns normal nonzero exit codes for program control flow. A signal, timeout, terminal relay error or missing result fails the attempt. The attempt retains the bounded stdout and stderr, the truncation flag and a null exit code when the code is unknown.

Structured agent calls use either a direct SandCrew sandbox specification or an existing sandbox ID. The attached sandbox stays under caller control. Supply only secret IDs. SandCrew resolves credentials and fallbacks. Follow-up calls scan and persist the previous transcript tail before SendMessage, reuse the attempt ID on delivery retries and read only the new turn. Send one turn at a time per session.

## Storage

The engine stores opaque continuation state with the attempt, including the session, device, transcript cursor, exec ID and any partial output. SandCrew retains the transcript under its own policy. Guest files are ephemeral. Only the workflow's explicit memory and recorded results travel between sessions.

## Security

Use the Logto client credentials grant for each target resource with its own scope, `ownsand:act-for-user`, `sandcrew:act-for-user` or `sandrun:act-for-user`, and send the owner's subject in `Delino-Acting-User`. Never follow redirects with a credential. Only the owner can inspect private results. SandCrew owns vendor credentials. The adapter does not forward service credentials, personal tokens or session secrets to guests. A management session cannot authorize its own work.

## Logging

Use structured logs with attempt ID, operation and status. Log transient failures with a fixed error code. Omit command arguments, prompts, transcripts, output, memory, raw upstream errors and credentials.

Log failed Logto token fetches according to the [authentication logging contract](repository-auth-contract.md#logging). The API log bridge forwards the warning with the registered resource and scope, failure kind, and HTTP status when applicable. Record one token timeout warning if a call or its enclosing worker turn reaches its deadline during a token fetch. This includes the five-second sandbox stream poll. A caller whose deadline expires while waiting for access to the token cache leaves without starting a fetch or emitting a token warning. A deadline after the token fetch completes also emits no token warning.

## Build and Test

Run `cargo test --locked -p sandflow-worker`. Build the worker and run `go test -count=1 ./servers/sandflow-api/internal/api` with `SANDFLOW_TEST_DATABASE_URL` and `SANDFLOW_TEST_WORKER` set as described in the [service contract](servers-sandflow-api-foundation.md). The tests exercise the public RPC boundary, delegated identity, continuation after interruption, terminal outcomes and cleanup. Release validation requires a linked SandRun organization, an eligible guest image, a SandCrew credential and the configured machine scopes.

## Dependencies and Integrations

Use Connect protobuf requests over HTTP. Generate the Rust messages from the repository schemas at build time. The worker reads Connect stream envelopes without exposing upstream error text. OwnSand, SandRun and SandCrew own membership checks and device assignment. SandFlow does not connect to devices directly.

## Change Triggers

Update this contract with changes to delegated permissions, execution policy, output limits or the continuation format. Keep the engine, SDK and RPC contracts aligned.

## References

- [SandFlow](project-sandflow.md)
- [Workflow engine](servers-sandflow-engine.md)
- [SandCrew RPCs](protos-sandcrew-api-contract.md)
- [SandRun RPCs](protos-sandrun-api-contract.md)
- [Authentication](repository-auth-contract.md)
- [Repository defaults](repository-defaults.md)
