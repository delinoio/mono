---
"ownsand-agent": patch
---

Add an unexported test hook that reports when `Export` has hashed a snapshot part, so that a test can check the hash happens before the upload URL request. The behavior of the agent does not change.
