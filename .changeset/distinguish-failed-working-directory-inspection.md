---
"ownsand-agent": patch
---

Report an exec whose working directory cannot be inspected (for example a permission or I/O error) as `OTHER` with a path-free message instead of `WORKING_DIRECTORY_INVALID`, which now means only that the directory does not exist or is not a directory.
