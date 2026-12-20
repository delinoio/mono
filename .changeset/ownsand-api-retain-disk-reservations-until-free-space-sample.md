---
"@servers/ownsand-api": patch
"ownsand-agent": patch
---

The control plane keeps the physical disk deduction of a `CREATING` base-image sandbox until a capability report lists the sandbox in the new `disk_setup_complete_sandbox_ids` field, which the agent captures before it measures the free disk. The first `CREATING` update, a full state report and a free-disk sample taken before the disk setup no longer release it, so overlapping creates cannot be admitted against the same free disk. A report without the field keeps the deduction.
