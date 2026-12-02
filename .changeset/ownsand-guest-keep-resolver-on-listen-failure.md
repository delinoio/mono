---
"ownsand-agent": patch
---

The guest helper opens the network tunnel listener before it writes `/etc/resolv.conf`, so a tunnel startup that fails to listen leaves the previous resolver configuration unchanged, and a failed resolver write closes both the listener and the TAP device.
