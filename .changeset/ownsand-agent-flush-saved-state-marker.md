---
"ownsand-agent": patch
---

On Linux, flush the saved-state directory after removing the completion marker, before a restored guest can run. A host crash or power loss can no longer bring the marker back and restore old memory against a changed disk.
