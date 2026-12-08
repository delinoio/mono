---
"ownsand-cli": patch
---

End the wait for the Windows credential-store lock at the cancellation or deadline of the command. The first credential read of a command and the reads before and after a Logto token refresh now return the context error while another process holds the lock, and a canceled command starts no further issuer request.
