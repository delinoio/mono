---
"ownsand-cli": patch
---

Preserve the group of the destination file when `file read --to` replaces it on Linux or macOS. If the CLI cannot set the group, the command fails, removes the temporary file and leaves the original file unchanged.
