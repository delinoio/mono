---
"@servers/ownsand-api": patch
---

Keep relay grant replacements within the limit of 32 grants per principal. When an agent accepts a replacement without ending the old grant and no slot is free, `AuthorizeRelay` now fails with `resource_exhausted` and a retry delay.
