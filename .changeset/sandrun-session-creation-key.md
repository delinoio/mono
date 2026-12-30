---
"@delino/sandrun-protos": patch
"@servers/sandrun-api": patch
"@servers/sandcrew-api": patch
"@servers/sandflow-api": patch
"sandrun-sdk": patch
"delino-cli": patch
---

Accept an optional UUID v7 when creating a SandRun dev session. Retries with the same owner, organization, profile and label return the existing session. SandCrew and SandFlow send stable IDs. The CLI and MCP tool accept caller-supplied IDs.
