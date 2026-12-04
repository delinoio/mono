---
"sandrun-api": patch
---

Reject whitespace in the hostname of `GITHUB_WEB_ORIGIN`, `GITHUB_API_ORIGIN` and `OWNSAND_API_ORIGIN` at startup, as `PUBLIC_ORIGIN` already did. Before, a value such as `https://github%C2%A0.example.test` was accepted.
