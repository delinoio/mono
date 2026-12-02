---
"ownsand-agent": patch
---

Cancel running snapshot exports and wait for them to release their temporary archives before the device removal wipes local data. New exports are refused once the removal starts.
