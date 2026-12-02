---
"sandrun-cli": patch
---

Resolve a Windows sync source or download destination that has a root but no drive, such as `\checkout` or `/out.txt`, against the root of the working directory's drive in the `sandrun` CLI and MCP server, instead of joining it below the working directory.
