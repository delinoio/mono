---
"delino-cli": patch
---

`delino ownsand` no longer moves a sandbox to the relay when the agent ends a peer-to-peer session and closes the connection at once, for example at the session expiry on a busy computer. The session now ends with the reason that the agent sent, and the next operation opens a new peer-to-peer session.
