---
"ownsand-agent": patch
---

Reject an executable path or environment value that is not valid UTF-8 when `service print` or `service install` renders the systemd unit, instead of writing a unit whose value systemd reads back changed.
