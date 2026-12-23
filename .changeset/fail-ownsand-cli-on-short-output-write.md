---
"ownsand-cli": patch
---

Fail with exit status 1 and a `short write` diagnostic when standard output accepts only part of a record, a JSON result or a `billing status` result (text fields and notes), and write nothing more of that result.
