---
"@apps/delidev": patch
---

Start DeliDev on Linux when the launcher passes an `argv[0]` that is not valid UTF-8, for example the path of a symbolic link with such a name. Before, the app stopped before it opened a window.
