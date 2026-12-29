---
"delino-gateway": minor
---

`run_action` now refuses inputs with two top-level field names that differ only by letter case. Send only one spelling of each field. The error names the conflicting fields before any gateway call or approval.
