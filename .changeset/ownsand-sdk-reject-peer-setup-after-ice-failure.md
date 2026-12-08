---
"ownsand-sdk": patch
---

Reject a peer session that finishes opening after its ICE connection has failed, so the handle falls back to the relay instead of using a dead peer path.
