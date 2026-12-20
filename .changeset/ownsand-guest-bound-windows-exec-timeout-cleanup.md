---
"ownsand-agent": patch
---

`ownsand-guest` on Windows now waits at most 5 seconds for the `taskkill /T /F` fallback that runs after a failed job cleanup of a timed-out exec. When the window ends, the helper stops the fallback, kills the direct child and publishes the terminal event with `timed_out` set, so a stalled `taskkill` no longer delays the end of the exec.
