---
"sandrun-cli": patch
---

Make the MCP `transfer_status` tool report a canceled or expired caller instead of the stored error of a failed transfer. A later poll still returns the stored error.
