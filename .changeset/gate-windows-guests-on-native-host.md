---
"ownsand-agent": patch
---

Offer Windows guests only on a native x64 Windows host: an x64 agent that runs under emulation on a Windows Arm64 host no longer reports the Windows guest or Windows base image, and rejects a Windows create before it prepares a disk.
