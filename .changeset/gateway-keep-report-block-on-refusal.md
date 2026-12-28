---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Keep the block from a vendor usage report until its reset when a later request or health probe is refused. Before, a short refusal could replace the block and Delino Gateway used the exhausted account again.
