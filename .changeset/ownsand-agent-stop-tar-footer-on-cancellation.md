---
"ownsand-agent": patch
---

Stop a canceled snapshot export before it writes the end-of-archive blocks of the tar stream, and report the cancellation as the export error.
