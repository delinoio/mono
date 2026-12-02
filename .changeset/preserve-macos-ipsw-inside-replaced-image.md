---
"ownsand-agent": patch
---

`image build --os macos` now refuses an `--ipsw` path inside the installed image directory or its backup directory, including through a symbolic link or `..`, before it changes staging. A successful build no longer deletes the restore image that the operator selected. Paths outside those directories, first installs and downloaded restore images behave as before.
