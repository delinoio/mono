---
"delino-i18n": patch
---

Deliver the `translations_up_to_date` status line to captured standard output when `translate` has no work. A forced exit could discard the line on a slow pipe while the command reported success.
