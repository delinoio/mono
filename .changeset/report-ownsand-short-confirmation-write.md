---
"ownsand-cli": patch
---

Exit with status `1` when the standard error writer accepts only part of a text confirmation of `org delete`, `org transfer`, `member remove`, `snapshot delete` or `template delete`. The server operation stays in effect.
