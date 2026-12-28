---
"@console/sandcrew": patch
---

Keep the message ID of every send that did not succeed, so that retrying an earlier message after another one failed does not send it to the agent twice.
