---
"delino-gateway": patch
---

`delino-gateway setup` and `delino-gateway mcp install` can now replace an existing setting object in a JSON or JSONC file that keeps other settings on the same line, such as a one-line file. Before, the command failed and changed nothing.
