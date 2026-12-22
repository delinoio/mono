---
"ownsand-agent": patch
---

On Windows, an image build now stops before it removes staging when it cannot tell where the `--iso` or `--guest-binary` path leads, for example through a junction with an NT device target. It also checks the path below a reparse point that is not a link, such as a cloud placeholder directory.
