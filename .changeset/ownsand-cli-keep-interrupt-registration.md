---
"ownsand-cli": patch
---

Keep one interrupt registration for the whole run so that a second Ctrl-C that arrives right after the first one always ends a command that does not return after the cancellation. A normal process ends by SIGINT again, and a process that started with SIGINT ignored exits with status 130.
