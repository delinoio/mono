---
"@apps/sandcrew": patch
---

Reject an unspecified or unknown vendor in the mock `GetAgentOptions` with `invalid_argument`, like the control plane. A supported vendor still returns its advertised options, or empty lists when it advertised none.
