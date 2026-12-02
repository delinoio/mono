---
"sandrun-api": patch
---

End each OwnSand sandbox status read of an active runner after 15 seconds. An unresponsive OwnSand no longer blocks the driver from reloading its runner or processing a deletion while it holds the lease.
