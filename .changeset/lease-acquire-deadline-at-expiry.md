---
"@servers/sandrun-api": patch
---

End the lease acquisition callback context at the confirmed expiry deadline, so a scheduling delay cannot let acquisition work run past the expiry.
