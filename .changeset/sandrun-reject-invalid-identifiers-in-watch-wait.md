---
"sandrun-cli": patch
---

Reject organization and dev session identifiers that are not valid UTF-8 in the Go SDK watch and wait helpers instead of retrying them until the context ends.
