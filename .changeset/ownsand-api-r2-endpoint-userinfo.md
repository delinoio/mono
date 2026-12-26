---
"@servers/ownsand-api": patch
---

Stop startup when `R2_ENDPOINT` carries URL user information. Signed snapshot URLs that devices receive carried it. Remove user information from the endpoint before you upgrade.
