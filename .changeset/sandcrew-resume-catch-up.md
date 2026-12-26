---
"@servers/sandcrew-api": patch
---

Fix a session that could stay in `RESUMING` when its event stream was already
open as SandCrew saw the dev session run again.
