---
"@apps/console": patch
"delino-ui": patch
---

Session secret values in the SandCrew console use a multiline password field that keeps line feeds and counts them in the 32 KiB size limit. `delino-ui` `PasswordInput` accepts a `multiline` prop for multiline password fields.
