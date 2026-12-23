---
"@servers/sandrun-api": patch
---

A Devin claim release no longer follows a redirect that changes its POST into a GET, so SandRun keeps the claim held and retries the release.
