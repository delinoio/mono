---
"ownsand-agent": patch
---

On macOS hosts, Linux sandboxes get a private disk when the configured base image is a symbolic link. For Linux and macOS guests, a confirmed VM exit during clock synchronization triggers a cold boot from the snapshot if the create request is still active.
