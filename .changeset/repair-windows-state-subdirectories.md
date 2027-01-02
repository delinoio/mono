---
"ownsand-agent": patch
---

On Windows, the agent now restores inherited permissions when a required state subdirectory has an empty DACL. It keeps the files in that directory.
