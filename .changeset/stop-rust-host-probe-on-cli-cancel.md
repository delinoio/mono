---
"@apps/delidev": patch
---

Stop the `rustc -vV` host probe, with its process group, when a signal cancels the Linux Tauri CLI preparation. The wrapper previously ran the probe before it handled signals, so a canceled preparation could leave the probe running after the wrapper exited.
