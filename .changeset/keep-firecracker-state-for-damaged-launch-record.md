---
"ownsand-agent": patch
---

Keep the Firecracker VM directory and launch record, and report a cleanup error, when `Delete` finds a launch record that exists but cannot be decoded or has an unsupported shape. The agent no longer reports the sandbox deleted while its process may still run, sends no signal without ownership proof, and keeps the sandbox for a cleanup retry after a restart.
