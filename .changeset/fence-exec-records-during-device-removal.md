---
"ownsand-agent": patch
---

Stop the exec retention sweep and exec admission from writing `execs.json` while the device removal wipes the state directory. A finished removal now leaves only the enrollment lock file.
