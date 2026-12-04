---
"accounts-api": patch
---

Report a Resend client timeout that expires while the client reads the response body as a `network` failure in the `billing_email_failed` log, not as a `provider` failure. The send still reports that Resend may have accepted the email.
