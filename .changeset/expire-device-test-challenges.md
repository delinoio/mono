---
"ownsand-agent": patch
---

Made the in-process OwnSand device fixture reject a challenge at or after its advertised 60-second deadline with `unauthenticated`, in both `Authenticate` and `ConfirmRemoval`, and leave the nonce unconsumed, as the production service does. Only test code changes; the agent behavior does not change.
