---
"sandcrew-console": patch
---

A push notification for a session without a label now shows the untitled-session text of the receiving language. The push payload omits `label` for such a session, and a user label equal to `Untitled session` stays unchanged.
