---
"sandrun-api": patch
---

Treat a Devin request that ended `COMPLETED` without a recorded start as served work. Release now waits for the session status or the release grace and sends no unused-session operator message.
