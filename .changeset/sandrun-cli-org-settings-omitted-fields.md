---
"sandrun-cli": patch
---

Print `max_dev_sessions_per_user: none` or `{}` when the API reply omits the organization settings, and return an error when the reply omits the organization, instead of panicking.
