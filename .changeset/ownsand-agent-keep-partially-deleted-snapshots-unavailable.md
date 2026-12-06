---
"ownsand-agent": patch
---

Remove the published record of a snapshot, and flush its directory, before deleting the snapshot content, so a removal that fails partway no longer leaves a ready record next to partial content that a restart would reuse. The next start cleans the directory up, and a retried delete finishes it.
