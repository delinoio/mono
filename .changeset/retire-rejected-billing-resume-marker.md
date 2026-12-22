---
"@servers/ownsand-api": patch
---

Retire the marker of an automatic billing resume that the agent queue rejected when the immediate marker clear also fails. The next eligible pass on the same instance clears exactly that command ID and sends one fresh resume, also for an agent without resume fence support.
