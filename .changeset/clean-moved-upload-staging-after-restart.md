---
"ownsand-agent": patch
---

A restarted Linux or macOS guest helper now finds an upload destination directory that was renamed before the restart, and removes its temporary file there when the unfinished upload expires. Before, the helper dropped its cleanup record and the temporary file stayed.
