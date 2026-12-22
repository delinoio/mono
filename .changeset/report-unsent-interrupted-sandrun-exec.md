---
"sandrun-cli": patch
---

An interrupt during the sign-in token lookup of `sandrun session exec` now reports that the command did not start, instead of suggesting `sandrun session attach` for an exec that was never sent. The exit status stays 130.
