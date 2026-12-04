---
"ownsand-agent": patch
---

On Windows guests, a command that times out now falls back to `taskkill /T /F` when the job object cleanup terminates the job but leaves a process that it could neither assign to the job nor terminate. Before, the fallback ran only when the job itself failed. A process that exited meanwhile does not start the fallback.
