---
"ownsand-cli": patch
---

Reject an explicitly empty `--to` for `file read` and `--from` for `file write` with a usage error (exit status `2`) instead of using standard output or standard input. Omitting the flag still selects the standard stream.
