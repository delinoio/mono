---
"ownsand-api": patch
---

Honor caller cancellation while a command waits for room in the agent channel queue. A sandbox create canceled before queue admission releases its reservation if the agent channel remains open. Commands admitted before cancellation can still complete.
