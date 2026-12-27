---
"delino-gateway": patch
---

`skill install` now keeps its previous record when it cannot write the skill file. A later `--undo` or installation no longer says that somebody changed the file.

Overlapping `skill install` commands now run one at a time, so that a failed command cannot restore an old record over a successful installation.
