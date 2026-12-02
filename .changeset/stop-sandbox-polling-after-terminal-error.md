---
"ownsand-console": patch
---

Stop polling a settling sandbox on the list and detail pages after a not-found, permission-denied or unauthenticated refresh error. A retry that restores the sandbox resumes polling.
