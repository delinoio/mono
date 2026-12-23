---
"ownsand-agent": patch
---

The Windows guest helper now tries the clock privilege setup again after an error, and reads only the 32-bit result of the Windows clock call.
