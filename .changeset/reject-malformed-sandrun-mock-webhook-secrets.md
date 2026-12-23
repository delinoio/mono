---
"@apps/sandrun": patch
---

The console mock now rejects a malformed `whsec_` Codex webhook secret with `invalid_argument` on integration creation and credential replacement, as the control plane does.
