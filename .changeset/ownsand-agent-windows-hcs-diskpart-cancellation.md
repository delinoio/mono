---
"ownsand-agent": patch
---

Release the Windows drive-letter mutex without the DiskPart wait when DiskPart never starts, and stop a Hyper-V resume that the caller canceled during the state readback.
