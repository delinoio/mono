---
"ownsand-agent": patch
---

Stop in-flight Hyper-V sandbox creates before the agent closes the runtime or deletes a sandbox. A create that holds a compute system handle no longer outlives shutdown, and a canceled create starts no console worker.
