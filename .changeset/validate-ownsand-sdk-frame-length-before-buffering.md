---
"ownsand-sdk": patch
---

Reject a declared data channel frame length above the frame size limit before the decoder copies any body byte of that frame into its own buffer. The decoder now reads the length prefix first and no longer re-copies pending bytes on every message.
