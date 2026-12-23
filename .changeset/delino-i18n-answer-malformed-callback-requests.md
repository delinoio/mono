---
"delino-i18n": patch
---

Answer a sign-in callback request with a malformed target with `400`, and keep the sign-in pending. Before, such a request ended the `login` process and left the `operation.lock` directory behind.
