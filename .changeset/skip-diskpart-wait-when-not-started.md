---
"ownsand-agent": patch
---

Release the Windows image build drive-letter mutex without the DiskPart shutdown wait when DiskPart fails to start or the context ends before it starts, and keep the full wait after a started process.
