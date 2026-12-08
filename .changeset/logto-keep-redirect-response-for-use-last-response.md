---
"ownsand-cli": patch
"sandrun-cli": patch
---

Return the HTTP status or OAuth error of a 3xx response when the caller redirect policy returns `http.ErrUseLastResponse`, instead of a redirect policy diagnostic.
