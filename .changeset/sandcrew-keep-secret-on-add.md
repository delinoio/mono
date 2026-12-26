---
"@apps/sandcrew": patch
"@servers/sandcrew-api": patch
"@delino/sandcrew-protos": patch
---

Adding a session secret no longer replaces an existing secret with the same name when the settings page shows an older list. The console now reports that the name is in use.
