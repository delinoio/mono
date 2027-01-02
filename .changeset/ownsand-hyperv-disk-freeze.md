---
"ownsand-agent": patch
---

Preserve buffered writes in Hyper-V disk snapshots. A snapshot now requires a guest image that can freeze file system writes through the pause. Windows guests must identify all mounted fixed volumes and confirm that each VSS writer froze successfully. Update the Linux image or rebuild the Windows image before upgrading the agent.
