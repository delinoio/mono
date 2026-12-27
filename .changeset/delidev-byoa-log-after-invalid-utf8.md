---
"@apps/delidev": patch
---

Keep recording the log of `byoa` after it writes a line that is not valid UTF-8. Before, DeliDev stopped at that line and lost all later log lines of the connection.
