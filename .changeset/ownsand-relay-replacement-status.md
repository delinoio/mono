---
"ownsand-api": patch
---

Return `unavailable` for outstanding relay RPCs when a new agent relay connection replaces their connection, even if the old connection already received a result. The control plane can still deliver terminal notices after a normal agent half-close.
