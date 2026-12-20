---
"ownsand-agent": patch
---

Accept a relative kernel cache directory that starts with a hyphen in the kernel source helper. The helper qualifies it with `./` and ends the `mkdir` options with `--`, so a cold run creates the directory and publishes the verified archive in it.
