---
"ownsand-agent": patch
---

Keep the root file system of an OUTBOUND Firecracker sandbox frozen from the final flush through the vCPU pause, so a disk-only snapshot holds every write completed before the pause. Release the freeze on resume, rollback and cancellation, and refuse a disk-only snapshot of a pause without a confirmed durable boundary.
