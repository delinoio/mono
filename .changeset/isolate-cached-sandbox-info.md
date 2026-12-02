---
"ownsand-cli": patch
---

Keep a private copy of the sandbox record that a Go SDK handle caches, so a caller that changes a returned sandbox or an `Info()` result no longer changes the handle's record or races with other readers.
