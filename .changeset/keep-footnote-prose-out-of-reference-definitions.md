---
"delino-i18n": patch
---

A GFM footnote definition such as `[^1]: See the guide.` is now prose, not a link reference definition. The tool no longer protects its first word as a destination or adds a language prefix to it, the source-only route check skips it, and translation validation lets its text change. Links inside the footnote text keep their protection.
