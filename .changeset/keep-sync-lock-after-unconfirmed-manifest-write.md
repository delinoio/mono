---
"sandrun-cli": patch
---

Keep the sync lock and the recovery records when the final manifest write has an unknown outcome, such as a canceled caller after the server admitted the write. A later sync reports the sync lock until a forced sync, so the late write cannot replace a newer manifest.
