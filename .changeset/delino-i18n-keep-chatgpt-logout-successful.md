---
"delino-i18n": patch
---

Keep `logout` successful when the remote token revocation fails or is not confirmed: the local credentials are cleared, one warning is printed and the command exits with code 0. The account lock wait now uses a monotonic clock.
