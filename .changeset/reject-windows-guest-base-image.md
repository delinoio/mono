---
"sandrun-cli": patch
---

Reject `sandrun profile create --os windows` with a Linux or macOS base image unless `--template` is set, before any create request.
