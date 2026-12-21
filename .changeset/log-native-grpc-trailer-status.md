---
"@servers/accounts-api": patch
---

Log the actual status code in the `rpc` record of a native gRPC request that connect-go rejects before the interceptors run, such as an oversized or undecodable message. The mount logger now reads the status from the trailer representation of the response, so the record no longer shows `unknown`. The response to the client is unchanged.
