---
"ownsand-agent": patch
---

Keep `BASE_IMAGE_WINDOWS` in capability reports while an image install replaces the Windows base image. The probe now defers instead of reporting a missing image, the agent keeps its last Windows image result and retries on the next heartbeat, and both initial reports wait for one authoritative result.
