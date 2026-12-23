---
"@servers/ownsand-api": patch
---

Keep the export owner device when an earlier release retries a snapshot export on the same imported copy. Before, the retry could remove the owner when the original device was gone, and the copy could not get upload URLs.
