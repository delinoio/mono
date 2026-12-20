---
"ownsand-sdk": patch
---

End a relay stream with the idle error when bytes arrive at or after the 90-second idle cutoff and the consumer holds no event, instead of letting those bytes extend the stream.
