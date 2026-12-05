---
"ownsand-agent": patch
---

Enforce the Windows image build setup-file cleanup deadline at its boundary, so no guest probe or delete starts at or after the deadline and a file absence reported at or after it no longer confirms the cleanup.
