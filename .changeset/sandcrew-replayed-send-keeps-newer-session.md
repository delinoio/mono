---
"@console/sandcrew": patch
---

Request fresh session metadata instead of applying the reply of a retried message, so a stored reply from the first attempt cannot overwrite a newer session state such as Running.
