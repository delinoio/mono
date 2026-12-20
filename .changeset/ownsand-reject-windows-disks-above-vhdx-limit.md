---
"@servers/ownsand-api": patch
"ownsand-agent": patch
---

Treat a Windows guest disk above the 64 TiB VHDX limit as a permanent placement failure and reject it on the Windows agent before any disk is copied or grown.
