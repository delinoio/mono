---
"@servers/ownsand-api": patch
---

Stop a usage report pass that began before a lease handover from sending batches in the new lease period, and check the lease again after 10 seconds when the instance loses it during a report.
