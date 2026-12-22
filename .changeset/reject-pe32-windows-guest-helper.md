---
"ownsand-agent": patch
---

On Windows image builds, `ownsand-agent image build` now rejects a `--guest-binary` helper that declares the amd64 machine but has a PE32 optional header. Windows cannot run such a file.
