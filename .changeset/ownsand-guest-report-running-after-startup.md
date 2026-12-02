---
"ownsand-agent": patch
---

The Windows guest helper service reports `START_PENDING` until it owns its listener and its state directory and reports `RUNNING` only then, so a helper that fails to start never appears as running, and a stop request during the startup ends it. A stop or shutdown request also cancels the `--grow-disk` PowerShell command and waits for it to end, up to 5 seconds, before the service reports stopped, so a stopped or restarted service leaves no PowerShell child behind.
