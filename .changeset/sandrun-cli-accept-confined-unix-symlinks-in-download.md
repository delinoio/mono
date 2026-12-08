---
"sandrun-cli": patch
---

Accept download archives with a confined Unix symbolic link whose target uses `..` after another link, such as `shortcut/../../notes.txt`. The final link check resolves every staged link in filesystem order.
