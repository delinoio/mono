---
"@servers/sandrun-api": patch
---

Keep acting on the open agent request after the server clock steps backwards: a pending Cursor or Devin entry renews the open claim instead of queueing a second request, and a lost claim settles the open request.
