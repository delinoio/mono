---
"sandrun-api": patch
---

Read the request rows and their GitHub job details of ListRequests and GetRequest in one snapshot, so a retention delete between the two reads no longer returns a GitHub request without its job.
