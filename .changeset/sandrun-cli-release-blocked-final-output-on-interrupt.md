---
"sandrun-cli": patch
---

Release a blocked final JSON status write or incomplete-character flush on the first interrupt of `sandrun session exec` and `sandrun session attach`, so the command exits with `130` and a resume command. Skip the interrupt diagnostic when the interrupt abandoned a blocked guest standard error write, and write output from a private copy so an abandoned write cannot read a buffer that the caller reuses.
