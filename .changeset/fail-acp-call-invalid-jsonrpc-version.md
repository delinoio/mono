---
"byoa": patch
"@servers/sandcrew-api": patch
---

Fail the pending ACP call when a reply has a missing or unsupported `jsonrpc` version, so a malformed `session/prompt` reply ends the turn with one protocol error and queued prompts can start.
