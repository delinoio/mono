---
"sandrun-cli": patch
---

Reject OwnSand API key input on standard input that exceeds 1 MiB instead of truncating it and sending the truncated key.
