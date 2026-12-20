---
"@servers/sandrun-api": patch
---

Start no components when the lease worker is canceled while the lease acquisition is logged, and end the context of the lease acquisition callback with the worker, so a shutting-down instance no longer starts components that nothing stops.
