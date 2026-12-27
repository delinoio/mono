---
"delino-gateway": patch
---

The text output of `delino-gateway` now shows each control or format character in a next step, in an `Error:` line and in an `mcp install` preview as a `\u` escape sequence. Before, it removed control characters, so a printed command could name a different model, and it printed format characters such as a right-to-left override as they are.
