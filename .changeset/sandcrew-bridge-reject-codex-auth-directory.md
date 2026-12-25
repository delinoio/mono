---
"sandcrew-bridge": patch
---

Report `CREDENTIAL_MISSING` and exit with code 2 before installation when the Codex credential path `codex-home/auth.json` is a directory or another file that is not a regular file. A symlink to a regular file stays valid.
