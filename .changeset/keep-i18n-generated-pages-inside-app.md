---
"delino-i18n": patch
---

Stop `translate` before it sends a request when a generated page would be written outside the app, for example through a linked `docs/` directory.
