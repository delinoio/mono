---
"ownsand-agent": patch
---

Close the open relay connections of the userspace network stack on macOS and Windows when a network policy refresh blocks their destination. Allowed connections stay open.
