---
"@servers/ownsand-api": patch
---

Return `unavailable` and log the upstream failure when a gateway refuses a repeated billing link with an HTTP error that carries no Accounts RPC status. An explicit Accounts rejection keeps its status.
