---
"delino-gateway": patch
---

An interrupted `delino-gateway account connect --batch` now lists every account. Each account that the command did not send to the gateway is `failed` with the error code `not_attempted`, and the command exits with status 1. Before, those accounts had no entry, and the command could exit with status 0.
