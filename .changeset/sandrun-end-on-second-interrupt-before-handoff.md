---
"sandrun-cli": patch
---

End a command that is blocked on credential input when the second interrupt arrives after the first interrupt cancels the command and before the CLI hands off to the restored SIGINT disposition. The CLI no longer drops that interrupt. It ends by SIGINT, or exits with `130` when it inherited SIGINT as ignored.
