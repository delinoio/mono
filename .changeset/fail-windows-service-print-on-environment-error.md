---
"ownsand-agent": patch
---

Make `service print` on Windows fail with an error, and print no registration commands, when the service environment cannot be encoded for `reg.exe`. `service install` writes the value directly and is not affected.
