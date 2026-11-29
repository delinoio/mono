---
"sandrun-sdk": patch
---

Propagate upstream queue close errors when a caller ends the watch with `return()` or breaks out of a `for await` loop. End the watch without reconnecting.
