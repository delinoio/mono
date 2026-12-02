---
"ownsand-sdk": patch
---

`exec` now accepts a `timeoutMs` inside the last second of the protobuf Duration maximum (for example `315576000000500`), as the Go validator does. Before, it rejected any value above exactly 315576000000 seconds. Timeouts of 315576000001 seconds or more are still rejected.
