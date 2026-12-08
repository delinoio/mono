---
"ownsand-agent": patch
---

Fail `CopyTree` early with `ErrDestinationInsideSource` when the destination is the source directory or lies below it, instead of copying the tree into itself.
