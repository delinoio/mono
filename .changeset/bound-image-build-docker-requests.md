---
"ownsand-agent": patch
---

Bound the Docker create, label lookup, remove, image inspect and version requests of the Linux image and kernel builders, so a Docker client that never answers cannot block `HUP`, `INT` or `TERM` handling. A stalled create is followed by removal of the container by its label; a stalled lookup or remove retains the build stage and reports that the container may remain.
