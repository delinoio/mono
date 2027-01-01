---
"ownsand-agent": patch
---

Keep a versioned Windows launcher payload that is neither the selected nor the previous executable until it is at least 10 minutes old, so a launcher start that overlaps setup repair does not delete the new payload before setup writes the selection record.
