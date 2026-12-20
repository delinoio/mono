---
"ownsand-agent": patch
---

Keep a snapshot whose record survived but whose content directory is missing unavailable after an agent restart, so it can be cleaned up by a repeated delete instead of being used as a ready copy.
