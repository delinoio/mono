---
"@apps/sandcrew": patch
"@delino/sandcrew-protos": patch
---

Send a `client_request_id` with a new session and with a restart from a transcript, and keep it when you retry the same request, so that the service can recognize the retry.
