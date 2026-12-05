---
"sandrun-cli": patch
---

Reject exec and attach input that is not valid UTF-8 in the Go SDK before it acquires a credential or sends a request, instead of retrying the marshaling failure until the recovery window ends.
