---
"delino-cli": patch
---

Exit with status 130 when an interrupt cancels the initial stored sign-in lookup for `delino sandrun session exec`. Report that the command did not start and include the cancellation cause in text and JSON modes.
