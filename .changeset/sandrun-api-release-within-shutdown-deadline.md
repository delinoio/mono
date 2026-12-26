---
"@servers/sandrun-api": patch
---

Release the instance lease inside the shared shutdown deadline. Before, a database delete that waited could extend the lease worker shutdown, and delay the HTTP drain, by up to five seconds.
