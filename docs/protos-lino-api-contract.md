# Lino Connect API

## Scope

`protos/delino/lino/v1/lino.proto` owns the unary RPCs of `delino.lino.v1.LinoService`. The desktop and hosted API consume the generated Go and TypeScript bindings.

## Runtime and Language

Use the repository Buf v2 module, Go protobuf, Connect and protobuf-es toolchain. The workspace package `@delino/lino-protos` exports `./v1/lino_pb` for TypeScript.

## Users and Operators

The caller signs in to the desktop with Logto. Desktop RPCs use the Lino access token with scope `lino:use`. Only the caller's validated subject can own the assistant.

The [mobile share page](servers-lino-api-foundation.md#mobile-sharing) uses a separate registration with `lino:share`. Its `GetHome` response has only `user_id`. Its `SaveMemory` response has only `memory.memory_id`, including on a retry. It cannot use any other procedure.

## Interfaces and Contracts

- `GetHome` returns the caller's own subject, messages, settings, execution selection, tasks with checks and history, and briefings. Missing timestamps mean that the event has not occurred or no deadline applies. `MarkRead` sets a briefing's acknowledgement.
- `SendMessage` and `SaveMemory` accept independent UUID v7 request IDs. Reuse the same ID after a lost reply. `SaveMemory` requests no task. A file is a byte sequence up to 16 MiB with its original name and media type. `GetMemory` returns those bytes. `ListMemories` returns metadata and evidence. `UpdateMemory` replaces the title, user note and related IDs. `DeleteMemory` deletes a private memory.
- `ConfigureExecution` chooses a SandRun organization, runner profile and SandCrew vendor. Vendor credentials stay with SandCrew. `UpdateSettings` replaces the assistant preferences. Quiet hours are hours of day in the selected time zone. `UpdateTask` accepts pause, resume, stop and condition edits. An unspecified action is invalid.
- Timestamps are protobuf timestamps. Messages distinguish user words and assistant responses. Memory fields separate original material, optional extracted text (up to 8192 UTF-8 bytes), editable notes, inferences and evidence for a search result.
- The pending count includes turns with sessions. The running count reports turns with a SandCrew session ID. The blocked reason describes the first pending problem. The model and research counters report reservations since midnight UTC.
- Invalid arguments, missing resources and conflicting request IDs use the Connect codes `invalid_argument`, `not_found` and `already_exists`. Unauthorized callers receive `unauthenticated` or `permission_denied`.
- A full assistant queue rejects a new `SendMessage` with `resource_exhausted` and leaves its message and request ID unrecorded. An identical retry of an accepted message still succeeds. An `UpdateTask` action that the current task state disallows returns `failed_precondition`.
- The [Lino request limits](servers-lino-api-foundation.md#request-limits) return `resource_exhausted` (HTTP 429 for unary Connect) with an empty `delino.lino.v1.RateLimitDetail`. Clients identify these rejections by the detail because other failures can use the same code.

## Storage

The bindings have no storage. The [service](servers-lino-api-foundation.md) owns the durable records and file limits.

## Security

Never send model credentials, enrollment tokens, host paths or device secrets in a Lino request. A caller cannot supply or override the owner. Enforce authorization on every lookup, including a lookup by ID.

## Logging

Never log message bodies, originals, notes, inferences, conditions, token values or briefing text.

## Build and Test

Run `scripts/protos.sh generate` after schema edits, then `scripts/protos.sh check`, `scripts/protos.sh breaking origin/main` and `pnpm --filter @delino/lino-protos typecheck`.

## Dependencies and Integrations

The generated service describes the interface between [Lino Desktop](apps-lino-foundation.md) and the [Lino API](servers-lino-api-foundation.md).

## Change Triggers

Update the bindings, service and desktop with every schema change. Preserve existing field numbers and enum values.

## References

- [Project index](project-lino.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
