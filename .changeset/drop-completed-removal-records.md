---
"ownsand-agent": patch
---

Remove the record of each sandbox as soon as device removal deletes it, so that a restart after a partly failed removal does not delete it again.
