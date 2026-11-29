---
"ownsand-cli": patch
---

The OwnSand CLI rejects API origins with explicit ports above 65535 before sending a request. The error omits the configured URL.
