---
"ownsand-sdk": patch
---

A peer-to-peer session now ends when the ICE connection fails, even while its data channel still reports `open`. The next automatic operation then uses the relay, and a forced peer-to-peer operation opens a new session. A `disconnected` ICE state does not end the session.
