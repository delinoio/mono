---
"delino-gateway": patch
---

Fix errors on Windows when several `delino-gateway` commands use a saved login at the same time. A command could fail with "cannot read the saved logins", and a refreshed login could fail to save.
