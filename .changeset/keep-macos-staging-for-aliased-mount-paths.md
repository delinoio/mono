---
"ownsand-agent": patch
---

Keep the macOS image build staging directory when a readable mount path resolves through a symlink to the staging root or one of its descendants, and fail closed when the mount path cannot be resolved.
