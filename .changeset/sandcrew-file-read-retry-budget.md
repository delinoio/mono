---
"@servers/sandcrew-api": patch
---

Allow three empty guest file read attempts after a read makes progress, so that the event log replay and the `auth.json` read no longer fail one attempt early.
