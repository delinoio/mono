---
"delino-cli": patch
---

Copy the input of a `delino sandrun` output write before it runs in the background, so an abandoned write does not retain or read a caller buffer that the caller reuses after Write returns.
