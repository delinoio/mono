---
"ownsand-sdk": patch
---

Relay calls now go to the relay origin of their grant: the `relay_origin` of each `AuthorizeRelayResponse`, or the configured API origin when that field is empty. A renewed grant uses the origin of its own response. The SDK accepts only an origin with a host and the scheme of the API origin, an optional port from 1 to 65535, at most a single `/` as the path and no user information, query or fragment; any other value ends the operation with an `internal` error and sends no relay call. The SDK reuses one relay client for each distinct canonical relay origin.
