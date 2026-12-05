---
"ownsand-console": patch
---

The API key and template name fields no longer use a native `maxLength`, which counted UTF-16 units of the untrimmed text. The console now trims the name and checks its UTF-8 byte length on submit. A padded 100-byte name is sent in full, a valid multibyte name is accepted, and a name above 100 bytes shows a field error and sends no request instead of being cut off silently.
