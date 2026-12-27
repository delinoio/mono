---
"delino-gateway": patch
---

`delino-gateway account connect` and `account reconnect` now refuse `--key-limit` and `--key-expiration` when the key does not come from the OpenRouter sign-in. Before, the command saved the account and ignored these options. If the automatic choice selects another way, add `--oauth` for `openrouter`, or remove the options.
