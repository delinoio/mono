---
"@servers/sandrun-api": patch
---

Store an uncertain Devin operator message when the caller cancels a message call that may have reached Devin, so that a retried release does not send it again.
