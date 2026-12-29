---
"byoa": patch
"@apps/delino-docs": patch
---

Hide persistent Codex command rules by default. Hosts can opt in to show approvals that disclose the full command prefix and its scope across Codex sessions and projects.

Pair the updated Tauri plugin with a BYOA executable that supports the policy. The plugin passes an explicit policy on every connection so that older executables stop before serving requests.
