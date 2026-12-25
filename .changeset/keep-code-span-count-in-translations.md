---
"delino-i18n": patch
---

Tell the translation model to use each code span and link exactly as many times as the source does. In pages with many code spans, the model repeated one to make a sentence clearer. The validation then rejected the page on every run, and the remaining pages were not translated.
