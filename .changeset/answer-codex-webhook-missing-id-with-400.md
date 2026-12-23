---
"@servers/sandrun-api": patch
---

Answer an OpenAI Codex webhook delivery that has a timestamp and a signature but no `webhook-id` with HTTP 400 and the `invalid_payload` result, as the contract requires, and no longer with HTTP 401 and `invalid_signature`.
