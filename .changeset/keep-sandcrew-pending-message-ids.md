---
"@console/sandcrew": patch
---

Keep the message ID of every SandCrew message whose send failed, so retrying an earlier message after another failed send does not deliver the same prompt to the agent twice.
