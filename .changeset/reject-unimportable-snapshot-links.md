---
"ownsand-agent": patch
---

Fail a snapshot export before it requests upload URLs when the snapshot holds a symbolic link that the import would reject, such as a link to itself or a link that leaves the snapshot through another link.
