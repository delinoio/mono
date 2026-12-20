---
"delino-i18n": patch
---

Protect a code span after an angle-bracket autolink whose destination holds a backtick. The scanner now skips the whole autolink, so `validateTranslation` rejects a translation that changes that code span.
