---
"@servers/sandcrew-api": patch
---

Stop `sandcrew-bridge` from blocking when an inbox entry becomes a FIFO or another non-regular file before the bridge opens it. The bridge now skips that entry and continues with later inputs.
