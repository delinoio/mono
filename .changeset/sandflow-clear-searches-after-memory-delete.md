---
"@apps/console": patch
"@console/sandflow": patch
---

Discard the cached search results of a SandFlow memory document when the owner deletes it, so a repeated search no longer shows the deleted revisions.
