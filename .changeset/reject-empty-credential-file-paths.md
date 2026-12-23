---
"sandrun-cli": patch
---

Reject an explicitly empty `--credentials-file` on `sandrun integration create` and an explicitly empty `--api-key-file` on `sandrun ownsand link` with a usage error, instead of reading standard input.
