---
"sandrun-cli": patch
---

Keep legacy manifest entries with an ambiguous path (U+FFFD) unvalidated when a sync carries them below a skipped directory, so a later sync warns and keeps the guest file instead of planning its deletion.
