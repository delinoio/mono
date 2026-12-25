---
"@servers/sandrun-api": patch
---

Make the OwnSand test fake return `not_found` for a sandbox create request whose explicit organization differs from the client organization, as the OwnSand API does.
