---
"ownsand-agent": patch
---

A snapshot import whose local archive write fails now reports the local error (for example `RESOURCE_EXHAUSTED` for a full disk) even when the same read of the download body also returned an error. Before, the remembered body error replaced the write error and the import reported `download interrupted` (`DATA_LOSS`). A download-only failure keeps its sanitized text and a canceled import keeps the context error.
