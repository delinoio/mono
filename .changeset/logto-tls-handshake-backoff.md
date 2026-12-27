---
"delino-cli": patch
"delino-gateway": patch
---

Keep `login` polling when the TLS handshake with the Logto token endpoint times out. The poll interval doubles, as for a TCP connection timeout, instead of ending the sign-in.
