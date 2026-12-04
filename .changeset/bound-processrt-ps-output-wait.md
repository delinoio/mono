---
"ownsand-agent": patch
---

Bound the wait for `ps` output when the agent probes worker stop state or lists processes on macOS and Linux. A descendant that holds the output pipe can no longer block the probe past its timeout, and an incomplete probe reports an error.
