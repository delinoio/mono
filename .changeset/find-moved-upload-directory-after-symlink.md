---
"ownsand-agent": patch
---

A restarted Linux or macOS guest helper now finds a renamed upload destination whose path has `..` after a symbolic link to another file system. Before, it dropped the upload record and left the temporary file and its reservation behind.
