---
"@apps/delidev": patch
---

Declare macOS 13.0 as the minimum system version of the DeliDev app bundle and its disk image. The embedded CEF framework requires macOS 13.0, but the bundle declared Tauri's default of 10.13.
