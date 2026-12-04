---
"accounts-api": patch
---

Return a migration cleanup error during startup shutdown instead of exiting cleanly, and exit cleanly only when the shutdown cancellation is the sole migration error.
