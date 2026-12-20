---
"@servers/sandrun-api": patch
---

Read the GitHub job details of each queue watch batch in the same snapshot as its requests, so an organization deletion that commits during a batch no longer sends a request without its job details.
