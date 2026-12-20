---
"ownsand-agent": patch
---

`ownsand-guest` on Windows now treats an unexpected failure to identify a process of a timed-out exec's tree (for example access denied) as an incomplete cleanup. The helper still ends the verified processes through the job object, never touches the unverified process, and then runs the `taskkill /T /F` fallback. A process that is confirmed gone stays no error.
