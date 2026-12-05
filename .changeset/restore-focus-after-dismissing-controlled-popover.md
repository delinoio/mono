---
"delino-ui": patch
---

Return focus to the ordinary button that opened a controlled `Popover` after dismissal when the content has an `autoFocus` field. `PopoverContent` now defers React autofocus to the UI SDK while it opens, so the SDK captures the opener before the field takes focus.
