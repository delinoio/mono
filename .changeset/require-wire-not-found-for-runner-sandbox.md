---
"sandrun-api": patch
---

Retire a runner sandbox only on an OwnSand wire not_found. A not_found that an intermediary such as a gateway returned no longer ends the runner or clears its sandbox cleanup, and the driver retries it.
