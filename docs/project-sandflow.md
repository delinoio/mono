# Project: sandflow

## Goal

Run inline TypeScript programs and saved TypeScript and natural-language workflows with a shared history of steps, attempts, approvals and results.

## Project ID

`sandflow`

## Domain Ownership Map

- `apps/console/products/sandflow/`
- `servers/sandflow-api/`
- `protos/delino/sandflow/`
- `packages/sandflow-sdk/`

## Domain Contract Documents

- [protos-sandflow-api-contract](protos-sandflow-api-contract.md)
- [servers-sandflow-api-foundation](servers-sandflow-api-foundation.md)
- [servers-sandflow-engine](servers-sandflow-engine.md)
- [servers-sandflow-executor](servers-sandflow-executor.md)
- [apps-sandflow-console](apps-sandflow-console.md)
- [packages-sandflow-sdk](packages-sandflow-sdk.md)

## Cross-Domain Invariants

The web console at `https://console.delino.io/orgs/{slug}/sandflow` uses `https://sandflow.api.delino.io`. The Go API and Rust worker share durable run state through PostgreSQL. The API archives completed and cancelled run histories in Cloudflare R2 and keeps summaries in PostgreSQL. The API authenticates Logto users and persists workflow state independently of the browser. Programmable clients can use revocable `sandflow_` personal keys for WorkflowService only. Each key is hashed, optionally expiring and bound to its owner's live Accounts membership and SandFlow grant. Only Logto users manage [personal keys](servers-sandflow-api-foundation.md#personal-api-keys). The worker delegates as the verified owner through public OwnSand, SandCrew and SandRun APIs. A missing runner profile selects OwnSand directly. OwnSand selects a machine within the caller's authorized organization. No device-to-device tunnel is required.

TypeScript control flow runs in SJE inside a sandbox. The SDK exposes host operations through async functions. Until SJE supports persistent heap snapshots, recovery replays a pinned program against recorded results. A mismatch must suspend the run before any unmatched operation can execute. A new management session sees only its workflow's memory and current run context. User-authored text cannot expand the caller's rights.

## Change Policy

Update the affected contracts, bindings and consumers together when identity, dispatch, persistence or the wire protocol changes.

## References

- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [OwnSand](project-ownsand.md)
- [SandRun](project-sandrun.md)
- [SandCrew](project-sandcrew.md)

## Billing

A shared organization pays 1 credit for each successful command, agent, follow-up turn, sandbox provision, sandbox exec or snapshot step. Controller turns, script replay, waiting for approval, sleeps, events, polling, failed attempts and manual resolutions are free. See [execution billing](servers-sandflow-api-foundation.md#execution-billing).

## Archived run storage

SandFlow charges 30 credits per GiB per 730 hours for [verified run archives](servers-sandflow-api-foundation.md#archive-storage-billing). This charge is separate from successful steps. It covers no other data.
