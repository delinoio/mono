---
"ownsand-console": patch
---

Cancel uncached snapshot and template list reads before refreshing them after a template deletion, snapshot deletion or snapshot export, so an older response cannot replace the result of the write.
