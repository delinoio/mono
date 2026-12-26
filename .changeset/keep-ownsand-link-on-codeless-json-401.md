---
"@servers/sandrun-api": patch
---

Keep the OwnSand link valid when an intermediary answers with an HTTP 401 that has a JSON body without a Connect error code. Before, SandRun took this response as a rejection of the API key and stopped dispatch until an admin set a new key.
