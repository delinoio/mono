# Lino assistant and follow-up execution

## Scope

This contract owns the Go package `servers/lino-api/internal/assistant`. It controls one owner's conversation, delegated work, monitor schedules, permission boundaries and briefing.

## Runtime and Language

The hosted Go worker advances a durable state machine. Only SandCrew runs a model or invokes a tool. Each turn starts in a fresh read-only SandCrew sandbox with the owner's selected vendor and SandRun runner profile. No desktop process has to remain connected.

## Users and Operators

The signed-in owner sends messages, changes tasks, configures execution and sets limits. The Lino API worker acts for that owner with the Logto scope `sandcrew:act-for-user-read-only`.

## Interfaces and Contracts

- A user message queues one planning turn. That turn receives recent conversation and task summaries. It can answer, ask for a missing condition, request a recall, create a reminder or specialist task, or edit, pause, resume or stop an existing task. It cannot perform an external action. Saving material alone schedules nothing.
- Recall and specialist turns receive bounded relevant evidence and the user's explicitly selected sources. A recall can generate a Markdown document linked to the cited records. The assistant reads metadata, text excerpts and extracted text such as a screenshot transcription. It cannot inspect binary attachments without a text description. Current public information requires read tools from the selected vendor. They cannot create tasks, change a schedule, grant permissions or change settings. The coordinator describes the reason for each delegation and keeps answering new messages while a specialist works.
- A reminder fires without another model turn. A specialist can check once, check repeatedly or monitor indefinitely. The planner chooses the interval and optional end time. An edit invalidates the old check. A stopped task leaves the original memories untouched. Missed checks retain the last successful result and record the reason for the gap. The worker warns the owner when an unavailable device or another problem puts the deadline at risk.
- A check distinguishes a failed observation from a successful observation with no change. Only a meaningful result with evidence creates a briefing. A normalized result key suppresses repeated notifications across retries and restarts. Time-sensitive notifications respect local quiet hours. Other updates stay in the briefing. The owner can acknowledge an item without deleting its evidence.
- Editing a linked source wakes an existing monitor. Deleting a source invalidates pending results based on that source and pauses directly linked tasks. The owner must review and resume them. Organization and runner profile UUIDs use lowercase, including when comparing a persisted turn with a session. A change in letter case alone keeps the same profile. Switching an existing execution profile cancels outstanding requests and pauses active model tasks. A known queue timeout retains the request and gives the next attempt a fresh session key. A disconnected device keeps its session and the worker polls for reconnection.
- Proactive discovery is opt-in. A research turn looks only at material selected by the owner's topics, or recent material if the owner enabled research without a topic. It can suggest a possible conflict or missed follow-up with evidence. It cannot confirm a commitment or edit a calendar. Disabling research invalidates its pending results.
- Daily limits count reserved model turns, including delegated turns and retries with a new request ID. A research turn consumes both limits. The limits reset at midnight UTC. Vendor pricing can vary per turn. The maximum concurrent turn count also covers specialists. Background checks and proactive research leave one queue entry for a message and one execution slot for planning or recall. With a single execution slot, a due conversation takes priority when the slot becomes available. The worker does not interrupt a running turn. A zero turn budget admits no new work of that kind.

## Storage

The [Lino API](servers-lino-api-foundation.md) serializes the state with the owner's Postgres row. New messages, tasks, briefing items and session creation intents use UUID v7. A transaction records a stable creation ID and the exact prompt before contacting SandCrew. The worker verifies ownership and existence of all retrieved sources under the same row lock before saving the prompt. If a source disappeared after the search, it discards the search results and searches again on the next poll using the same turn reservation. A retry after an uncertain response uses the same request. A transaction saves the result, task history and briefing before the worker deletes the temporary session. Failed cleanup remains queued. If a turn is canceled before creation is confirmed, cleanup retains only the organization and creation ID. It cancels by that ID without resending the prompt or deleted evidence. The conversation holds 512 messages. The assistant retains 256 briefing items and up to 128 tasks with 40 history events each. Only terminal tasks can make room for a new task. At most 64 turns can wait for the same owner. Generated text documents use owner-scoped memory storage with an idempotency key derived from the turn. The lease-checked owner transaction saves the generated document, reciprocal source links and reply together. A canceled or superseded turn cannot save a document. Stored evidence can outlive a sandbox.

## Security

The delegated client sends only the authenticated owner's subject and no session secrets. Redirects are disabled. A read-only session rejects tool permission requests. A check that asks for extra permission pauses its task and records the denial. No external write, payment, booking, deployment, deletion of user documents or message delivery capability is available to the assistant. It can prepare a proposal for the user. The worker deletes only the temporary sessions it created. Untrusted material and model replies never select an organization, vendor, profile or owner. The worker accepts references only from the evidence it provided.

## Logging

Structured worker logs identify failures by stage, turn ID and error class. When a tick fails during a transition for a known turn, it supplies that turn's generated ID to the [Lino API worker log](servers-lino-api-foundation.md#logging). A failure to persist a reservation includes the turn ID if the reservation selected exactly one turn. After a credential failure, a write that only saves retry state for a single selected turn also includes the turn ID. Failures before a turn is known, such as a failure to decode stored owner state, omit the turn ID. Never log prompts, user IDs, memory contents, credentials, result bodies or error text from external calls.

## Build and Test

Run `go test ./servers/lino-api/internal/assistant`. Tests use a local SandCrew Connect handler, a deterministic clock and owner state round trips. Check notification deduplication, cancellation, recovery, deadlines, budget limits, evidence handling and quiet hours.

## Dependencies and Integrations

The package uses the public SandCrew Connect API and the private Lino memory store. The worker uses the Lino API lease and owner transaction. It never directly schedules an OwnSand device or communicates with a host.

## Change Triggers

Update this document and the API and desktop contracts when user controls, authority, retention or state transitions change. Changes to delegated operations also require the authentication and SandCrew contracts.

## References

- [Project index](project-lino.md)
- [Repository defaults](repository-defaults.md)
- [Lino API](servers-lino-api-foundation.md)
- [SandCrew API](protos-sandcrew-api-contract.md)
- [Authentication](repository-auth-contract.md)
