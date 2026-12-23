---
"@servers/accounts-api": patch
---

Refuse a redirect of the Logto Management token and profile requests to another scheme, host name or port than the configured endpoint, so the client secret and the access token never leave the configured origin. The refusal fails with the fixed status error and logs `logto_management_redirect_refused` without the redirect target.
