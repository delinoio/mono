---
"@servers/sandcrew-api": patch
---

Keep the service running when SandRun sends an exec stream response without an event. The collector now drops that stream and attaches again.
