---
"delino-i18n": patch
---

Store the selected language and its generation as one `localStorage` record (`<storageKey>.selection`), so a failed write cannot pair an older language with a newer generation. Startup and the queued persistence re-read read both values together. The plain language key stays as a best-effort mirror, and the plain language with the numeric `<storageKey>.generation` of earlier versions still loads when no valid record exists.
