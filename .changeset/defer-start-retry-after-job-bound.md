---
"sandrun-api": patch
---

Defer a GitHub runner start retry quietly when a webhook already bound the runner to its job, instead of logging a start failure.
