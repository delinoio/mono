---
"@servers/ownsand-api": patch
---

Fail the export of a snapshot whose owner device is the removed device when the export row has no owner device, so a surviving imported copy can retry instead of the export staying `EXPORTING` without an owner.
