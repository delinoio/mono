---
"ownsand-agent": patch
---

`ownsand-guest` now rejects a fixed staging path that reaches the destination itself (a case variant on a case-folding file system, a hard link or a symbolic link) as an invalid temporary path before it opens or truncates the file, so the destination keeps its previous content.
