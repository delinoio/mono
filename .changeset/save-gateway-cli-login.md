---
"delino-gateway": minor
---

Keep a CLI login with `--save`. `login EMAIL --save`, `cloud login --save` and, for a service token, `login --token --save` and `cloud login --token --save` store it in the OS keychain, or in a private file without one, for the exact server. Saved Cloud logins refresh automatically. `whoami` shows the account, workspace and expiry, and `logout` revokes and deletes the login. Without `--save`, the CLI stores nothing.
