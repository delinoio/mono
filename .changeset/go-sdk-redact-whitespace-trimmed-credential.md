---
"ownsand-cli": patch
"@servers/sandrun-api": patch
"sandrun-cli": patch
---

Redact the whitespace-trimmed form of the API key in SDK errors, as well as the form the caller gave, because Go's HTTP/1.1 transport trims whitespace at the end of a header value that a server or proxy may echo.
