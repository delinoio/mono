---
"sandrun-api": patch
---

Stop storing the account login from the payload of installation actions other than a verified suspension action. A redelivered old `created` or `new_permissions_accepted` payload no longer overwrites the login after an organization rename.
