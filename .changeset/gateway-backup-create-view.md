---
"delino-gateway": minor
---

Backup jobs that use a service account without `view` now receive `permission_denied` from `backup.create`, even if the account has `manage_keys`. Use `service.create` to create a replacement account with `view` and `manage_keys`. Replace `DELINO_GATEWAY_TOKEN` in the job and verify that it can create an archive before retiring the old account.
