---
"sandrun-api": patch
---

Retry a GitHub runner registration removal that GitHub answers with `401`. A `401` means that GitHub rejected the installation token, for example because the token expired after SandRun checked it. SandRun now keeps the sandbox and the cleanup mark and retries with a new token. Before, it treated the `401` as a permanent answer and deleted the sandbox while the runner registration still existed on GitHub.
