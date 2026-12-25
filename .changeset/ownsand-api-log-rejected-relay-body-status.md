---
"@servers/ownsand-api": patch
---

Log the status that the client received for a relay request whose body Connect rejected. The `rpc` and `relay_rpc` records of a body that cannot be read or decoded now carry the Connect code, such as `invalid_argument` or `resource_exhausted`, and no longer record `canceled`.
