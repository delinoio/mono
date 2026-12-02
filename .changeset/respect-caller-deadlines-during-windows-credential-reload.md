---
"sandrun-cli": patch
---

On Windows, `sandrun` now stops waiting for the credential store lock when the command's deadline or cancellation ends while it reloads credentials for a token refresh. Before, a held lock could keep `session wait` pending past its `--timeout` for up to 30 seconds. A lock that releases in time still lets the refresh succeed.
