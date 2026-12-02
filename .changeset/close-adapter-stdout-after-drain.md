---
"sandcrew-bridge": patch
---

Close the adapter stdout reader once the ACP output is drained, so each finished agent no longer leaks a file descriptor.
