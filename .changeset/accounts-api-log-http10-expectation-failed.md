---
"accounts-api": patch
---

`accounts-api` now logs an `http_request` record for an HTTP/1.0 request with an unsupported `Expect` header when keep-alives are disabled. In that case `net/http` answers `417` without a `Connection: close` header, and the observer missed the response. The HTTP/1.1 `417` still needs `Connection: close`.
