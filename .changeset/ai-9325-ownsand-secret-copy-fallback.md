---
"@apps/console": patch
"delino-ui": patch
---

Make a failed one-time secret copy keyboard-accessible in the secret dialog. The secret is now a read-only field that joins the Tab order and takes focus with its value selected after a failed copy, so the platform Select All shortcut selects only the displayed secret instead of unrelated dialog text.
