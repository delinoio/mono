---
"@servers/ownsand-api": patch
---

Record the `ownsand_data_path_signaling` counter for each successful `OpenSession` (`PEER_TO_PEER`) and `AuthorizeRelay` (`RELAY`) call, labeled by RPC and `DataPathTransport`, so operators can compare the signaling transports in metrics as well as in logs.
