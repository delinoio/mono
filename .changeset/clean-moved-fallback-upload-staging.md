---
"ownsand-agent": patch
---

A Linux or macOS guest helper now removes all files of an expired unfinished upload after its destination directory was renamed, also when the upload reservation is in that directory because the destination is on another mount. Before, the temporary file and its seed link stayed in the renamed directory.
