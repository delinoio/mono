---
"sandrun-cli": patch
---

Wait up to 10 seconds for canceled sync and download workers when `sandrun mcp` shuts down, so a canceled sync releases its guest lock and a canceled download removes its staging directory before the process exits. The server starts no transfer after shutdown begins.
