---
"@apps/delidev": patch
---

Apply the DeliDev launcher and App Store icons after `tauri android init` and `tauri ios init`, which otherwise leave the Tauri template artwork in the generated projects. The iOS marketing icon is now 1024x1024 without an alpha channel, and the wrapper keeps it opaque after `tauri icon`. Desktop icons are unchanged.
