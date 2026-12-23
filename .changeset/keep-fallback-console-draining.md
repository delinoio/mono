---
"ownsand-agent": patch
---

Keep the console of a macOS Linux guest draining when a cold boot follows a failed memory-state restore whose console log write is still stalled. Until that write returns, the agent discards the console output of the cold-boot attempt, so the guest does not block.
