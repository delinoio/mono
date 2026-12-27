---
"@servers/sandcrew-api": patch
---

Make `sandcrew-bridge` write `CREDENTIAL_WATCH_FAILED` when the credential check before `agent_exited` is the first failed read of a failing period.
