---
"ownsand-agent": patch
---

Make `service print` on Windows refuse to print commands when the source or launcher executable path holds two or more percent signs, because Command Prompt would expand them and the printed commands would run or register another program. `service install` is not affected.
