---
"ownsand-agent": patch
---

Make `build-kernel.sh` exit with status 1 when it cannot remove its staging directory after a complete publication, so a leftover stage is no longer reported as success. The published kernel files stay in place and an earlier nonzero status is kept.
