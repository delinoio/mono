---
"ownsand-agent": patch
---

Read a local release manifest in `release-manifest verify`, `sign` and `add-release` up to 1 MiB plus one byte, so an oversized or endless file fails with the size error without being read in full. `sign` now reports the size error before it decodes the manifest.
