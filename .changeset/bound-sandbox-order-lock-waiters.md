---
"ownsand-api": patch
---

Stop sandbox ordering-lock waiters from holding session connections and slots. A pause that waits for a busy sandbox now polls the lock, one organization can have a limited number of concurrent pause requests per instance (more return retryable `unavailable`), and the billing enforcer keeps a reserved slot.
