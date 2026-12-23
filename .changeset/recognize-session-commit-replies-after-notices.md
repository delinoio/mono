---
---

Fix the SandRun API test fixture that drops a COMMIT reply on a dedicated session. It now skips notices that PostgreSQL sends before the COMMIT acknowledgment. No released behavior changes.
