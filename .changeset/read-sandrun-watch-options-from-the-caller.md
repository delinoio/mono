---
"sandrun-sdk": patch
---

Fix `client.watchQueue` with an options object that has accessor properties. It threw a `TypeError` for a getter backed by a private field and opened no stream.
