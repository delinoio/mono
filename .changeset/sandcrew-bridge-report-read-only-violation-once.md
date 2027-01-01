---
"sandcrew-bridge": patch
---

Report a read-only mode violation once. After the adapter leaves the required `READ_ONLY` vendor mode, later session updates from the adapter before it stops no longer write repeated `bridge_error` `ACP_PROTOCOL_ERROR` events and log records.
