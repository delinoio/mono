---
"ownsand-agent": patch
---

Reserve disk space during memory-state pauses so concurrent saves account for each other. If there is too little space for a new pause, the sandbox stays running and the pause returns `resource_exhausted`.
