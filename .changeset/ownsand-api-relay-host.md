---
"ownsand-api": minor
"@delino/ownsand-protos": patch
---

Serve the relay host `ownsand-relay.api.delino.io` next to `ownsand.api.delino.io` from the same deployment. `AuthorizeRelay` returns the new `relay_origin` field from the `RELAY_ORIGIN` setting, so that callers send their relay streams to the relay host, which has no HTTP proxy. The default STUN URL is now `stun:ownsand-relay.api.delino.io:3478`.
