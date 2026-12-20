---
"@servers/ownsand-api": patch
---

Read the export state, the copy list and the export manifest of the source snapshot from one committed read after the placement device locks, so a create no longer imports from a manifest that the export verifier already deleted.
