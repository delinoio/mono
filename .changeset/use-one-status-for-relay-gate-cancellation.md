---
"@servers/ownsand-api": patch
---

Return the same status in the response and in the `relay_rpc` and `rpc` log records when a relay call ends before its handler runs and the call deadline passes while the request gate closes the stream, because the gate now decides the cancellation status once, before it claims the call.
