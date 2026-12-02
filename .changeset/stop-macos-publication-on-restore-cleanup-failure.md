---
"ownsand-agent": patch
---

`image build --os macos` now stops before it replaces the installed image when it cannot remove the downloaded restore image from staging, and reports the removal error. Before, it ignored the error and could publish the multi-gigabyte download inside the active image.
