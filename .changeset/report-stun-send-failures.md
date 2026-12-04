---
"ownsand-api": patch
---

Count STUN responses whose write fails in a distinct `send_failed` field of the `stun_stats` record instead of dropping them silently. A failed write is not counted as a response, and the server keeps answering later requests.
