---
"@servers/sandrun-api": patch
---

Keep the waiting work of a runner profile when its deletion is denied. Before, a deletion that the final membership check denied could already have deleted a waiting runner and failed its request.
