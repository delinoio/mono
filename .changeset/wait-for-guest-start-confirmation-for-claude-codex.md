---
"@servers/sandrun-api": patch
---

Reserve the runner program exec ID for Claude Code and OpenAI Codex runners, so a paused attach that only admits the exec no longer marks the runner ready before the guest starts the program. Apply database migration `00032_claude_codex_program_start.sql` after the old lease workers stop.
