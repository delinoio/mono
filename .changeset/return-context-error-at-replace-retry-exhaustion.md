---
"ownsand-agent": patch
---

Report a canceled or expired context, not the transient rename error, when a snapshot publication ends together with its rename retry budget. Capture and import now map such a stop to the canceled or deadline-exceeded status.
