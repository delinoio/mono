---
"@servers/sandrun-api": minor
"@delino/sandrun-protos": patch
---

Retire vendor-initiated agent sessions. Before upgrading, drain external sessions and remove their profiles and integrations using the previous release. SandCrew continues to use dev sessions and GitHub Actions continues to use self-hosted runners.
