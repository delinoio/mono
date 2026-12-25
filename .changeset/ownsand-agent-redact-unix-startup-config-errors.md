---
"ownsand-agent": patch
---

Omit environment values from the startup error that `ownsand-agent run` writes to the systemd and launchd service logs. The error names the invalid setting and its reason, and the exit status stays 2.
