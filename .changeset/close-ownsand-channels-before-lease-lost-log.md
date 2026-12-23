---
"@servers/ownsand-api": patch
---

Close agent channels on lease loss before writing the `lease_lost` warning, so a blocked log output does not keep agents connected to the former lease holder.
