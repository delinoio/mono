---
"ownsand-cli": patch
"sandrun-cli": patch
---

Return the caller's deadline error when the wait for the credential store lock ends at the same instant as the caller deadline. The wait no longer reports a lock timeout in that case.
