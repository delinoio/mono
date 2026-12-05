---
"delino-ui": patch
---

Keep focus on the trigger when `PopoverContent` opens with `initialFocus="none"`, even when a field inside has `autoFocus`. Other initial focus settings are unchanged. Automatic initial focus in `Dialog`, `AlertDialog`, `Drawer` and `Popover` now selects a marked top-level `contenteditable` host without a `tabindex` attribute, which Chromium reports with a DOM `tabIndex` of -1.
