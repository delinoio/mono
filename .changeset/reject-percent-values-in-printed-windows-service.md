---
"ownsand-agent": patch
---

Make `ownsand-agent service print` on Windows fail with a clear error, and print no command, when a selected service environment value holds percent signs that Command Prompt would expand. `service install` writes the value directly and keeps working.
