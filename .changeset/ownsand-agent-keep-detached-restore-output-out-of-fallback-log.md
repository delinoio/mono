---
"ownsand-agent": patch
---

Keep the output of a detached macOS restore console drain out of the fallback console log. A drain write that waits behind another log write now sees the detach when it gets its turn, so late restore bytes can no longer append to the log or use up the cap of the cold-boot fallback.
