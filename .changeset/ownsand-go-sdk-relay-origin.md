---
"ownsand-cli": patch
"sandrun-api": patch
---

The Go OwnSand SDK sends the relay requests of each grant to the `relay_origin` that `AuthorizeRelay` returns, or to the API origin when the field is empty. It rejects a relay origin with another scheme than the API origin, a path, a query, a fragment or user information.
