---
"@servers/sandrun-api": patch
---

Write the `lease_lost` log of a lease release in the background after the component drain, so a blocked log sink cannot stall the lease worker shutdown or delay the public HTTP drain.
