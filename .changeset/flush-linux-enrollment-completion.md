---
"ownsand-agent": patch
---

On Linux, flush the state directory after `enroll` writes the control plane origin and again after it writes the completed identity, and report a failed flush as an enrollment error instead of success.
