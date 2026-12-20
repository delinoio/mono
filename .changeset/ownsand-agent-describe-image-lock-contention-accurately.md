---
"ownsand-agent": patch
---

Describe a held image lock without claiming that another process holds it. The build in progress error, the image destination lock error and the deferred recovery log now state that the lock is held, which is also true when another build in the same process holds it.
