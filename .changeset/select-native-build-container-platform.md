---
"ownsand-agent": patch
---

Build the Linux guest kernel in a container of the Docker daemon's platform when `DOCKER_DEFAULT_PLATFORM` is unset and the cached base image is for another architecture. Give each build container a unique label before it is created, so the build wrappers also remove a container whose create response was lost, and keep the stage when removal cannot be confirmed.
