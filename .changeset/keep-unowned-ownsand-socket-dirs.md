---
"ownsand-agent": patch
---

Make the process test runtime remove the external socket directory of an untracked sandbox only when the sandbox owns it. The runtime now marks the directory with the sandbox ID, so a damaged `socket-dir` record that names another `osb-` directory no longer deletes it.
