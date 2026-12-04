---
"ownsand-api": patch
---

End the wait for the relay writer with `unavailable` when the stream closes during forwarding, for example at the receive queue limit, instead of waiting for the forwarding deadline and returning `deadline_exceeded`.
