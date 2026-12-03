---
"ownsand-api": patch
---

Record the importer copy in the state report when an import result was lost and the export verification then failed the parent snapshot, so a later snapshot deletion cleans up the importer.
