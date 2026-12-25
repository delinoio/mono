---
"@servers/sandrun-api": patch
---

Report the explicit Connect code in the RPC log, the OwnSand call log and the `sandrun_ownsand_calls` metric when the cause of the error wraps a context error. Before, an `unavailable` error that wrapped a context deadline was recorded as `deadline_exceeded`, which did not match the status that the client received.
