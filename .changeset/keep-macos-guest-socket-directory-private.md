---
"ownsand-agent": patch
---

On macOS, the process test runtime now sets the private guest helper socket directory to mode `0700` after it creates the directory. Before, an agent umask such as `0277` or `0177` removed the owner's access, and the guest helper could not create or reach its socket.
