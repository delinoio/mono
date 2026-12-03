---
"ownsand-agent": patch
---

Bound the Docker create, image inspect and remove requests of the Linux image and kernel builders, so a Docker client that never answers cannot block `HUP`, `INT` or `TERM` handling. A stalled create or remove retains the build stage and reports the container that may remain.
