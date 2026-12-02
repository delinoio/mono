---
"ownsand-agent": patch
---

Keep `BASE_IMAGE_MACOS` and the hardware model of the image in capability reports while an image install replaces the macOS base image. The probe now reads the image under shared publication access and defers instead of reporting a missing image, the agent keeps its last macOS image result and retries on the next heartbeat, and both initial reports wait for one authoritative result.
