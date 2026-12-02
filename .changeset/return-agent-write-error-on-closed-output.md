---
"ownsand-agent": patch
---

Return the documented write diagnostic and exit code 1 when standard output or standard error is a closed pipe on Linux and macOS, instead of ending the agent with SIGPIPE.
