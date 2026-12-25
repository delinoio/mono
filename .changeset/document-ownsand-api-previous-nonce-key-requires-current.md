---
---

Document that `NONCE_KEY_PREVIOUS` requires an explicitly configured `NONCE_KEY`, in the contract and the environment example. Startup generates a random current key only when `NONCE_KEY` is unset. The example file is not read at runtime and the server behavior is unchanged. Nothing is released.
