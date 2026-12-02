---
"sandrun-api": patch
---

Send one Devin operator message when SandRun retries a failed claim release. SandRun stores the confirmed message on the claim, so a retry does not send it again.
