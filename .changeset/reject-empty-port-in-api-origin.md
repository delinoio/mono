---
"sandrun-sdk": patch
---

Reject a written API origin with an empty port, such as `https://api.example.test:` or `https://[::1]:/`, with `SandRunConfigError` before any request.
