---
"@servers/sandrun-api": patch
---

Ignore GitHub jobs whose `sandrun-<profile name>` or `self-hosted` label has surrounding whitespace, instead of trimming the label and creating a runner request.
