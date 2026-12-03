---
"sandrun-api": patch
---

Forward a Windows guest path that starts with `\??\` (a root local device path such as `\??\C:\docs\readme.txt`) to OwnSand unchanged for dev session file reads and writes. Before, SandRun joined it to the workspace directory.
