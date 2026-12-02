---
"sandrun-cli": patch
---

Stop advertising Windows base images in `sandrun profile create` and `update`, and reject them locally with a diagnostic that names `--template`.
