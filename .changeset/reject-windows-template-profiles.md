---
"sandrun-api": patch
---

Reject a runner profile whose OwnSand template has a Windows guest OS when the organization has an ACTIVE OwnSand link. OwnSand creates Windows guests only with NONE networking, so SandRun could never provision a runner for these profiles.
