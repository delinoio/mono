---
"ownsand-cli": patch
---

The debug log now records a relay `exec` or file read as failed, with its Connect code, when the request cannot be sent, for example because the command is canceled or a deadline passes during the send. Before, the log recorded the call as successful.
