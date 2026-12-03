---
"accounts-api": patch
---

Close metrics connections that have not sent a request when shutdown starts, so an idle connection no longer holds the drain until its deadline and turns a normal stop into an error exit.
