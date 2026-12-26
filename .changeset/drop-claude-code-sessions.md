---
"@servers/sandrun-api": minor
"@apps/sandrun": minor
"sandrun-cli": minor
"@delino/sandrun-protos": patch
"@apps/delino-docs": patch
---

SandRun no longer runs Claude Code sessions, and its server image no longer contains the Claude Code program. You can still see and delete a Claude Code integration and its runner profiles, but you cannot create, change or use them. SandRun cancels waiting Claude Code requests. A session that already runs continues to its end. Delete the runner profiles of your Claude Code integration and then the integration, and revoke its environment key at Claude. `sandrun integration create` no longer accepts `--vendor claude-code`.
