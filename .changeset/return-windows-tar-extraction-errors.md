---
"ownsand-agent": patch
"sandcrew-bridge": patch
---

Return an extraction error if Windows link resolution panics during tar extraction. A failed OwnSand snapshot import discards the partial snapshot and leaves the agent running.
