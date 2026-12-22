---
"ownsand-sdk": patch
---

End a `writeFile` retry at the end of its 60-second recovery window while a replacement peer-to-peer session is still being set up. The write now fails with the last recorded failure and sends nothing more, instead of waiting until signaling settles or the handle closes.
