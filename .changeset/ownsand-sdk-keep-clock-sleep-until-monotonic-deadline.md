---
"ownsand-sdk": patch
---

Keep the system clock sleep until its monotonic deadline. A timer that fires up to 1 ms early no longer ends the sandbox create retry window before its 60-second deadline.
