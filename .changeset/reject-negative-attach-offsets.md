---
"sandrun-cli": patch
---

Reject a negative `--stdout-offset` or `--stderr-offset` in `sandrun session attach` as a usage error (exit `2`) before the CLI sends any request, instead of exiting `255` with a stream failure.
