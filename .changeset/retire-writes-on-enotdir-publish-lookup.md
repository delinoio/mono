---
"ownsand-agent": patch
---

Treat `ENOTDIR` as absence when the guest looks up the private publication name after a write, so a finished write whose path now runs through a regular file is retired instead of being retried on every sweep.
