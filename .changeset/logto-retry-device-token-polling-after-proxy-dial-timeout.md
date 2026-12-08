---
"ownsand-cli": patch
"sandrun-cli": patch
---

Keep polling for a device token after a proxy dial timeout. The timeout inside the `proxyconnect` error is now found in the whole error chain, so the poller doubles its interval instead of ending the login.
