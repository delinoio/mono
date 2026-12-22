---
"@servers/sandrun-api": patch
---

Keep acting on the open agent request after the server clock steps backwards: a pending Cursor or Devin entry renews the open claim instead of queueing a second request, a lost claim settles the open request, and an OpenAI Codex session failure ends the open request and retires its runner.
