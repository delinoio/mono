---
"sandrun-cli": patch
---

Count a received download chunk in the progress even when its local write fails, so `BytesDone` reports the bytes received as documented.
