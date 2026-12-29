---
"ownsand-agent": patch
"@servers/sandcrew-api": patch
---

Reject sparse tar entries during OwnSand snapshot imports and SandCrew's pinned Node.js installation. Sparse entries can expand beyond the size of the tar data.
