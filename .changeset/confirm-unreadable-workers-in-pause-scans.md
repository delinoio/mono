---
"ownsand-agent": patch
---

Report an error when the process runtime cannot read the details of a live member of a tracked worker group. The worker enumeration and the final pause confirmation scan now classify unreadable process entries in the same way as the first confirmation scan, so a pause no longer succeeds with an unconfirmed worker.
