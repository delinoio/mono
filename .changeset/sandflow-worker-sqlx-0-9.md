---
"@servers/sandflow-api": patch
---

Update the SandFlow worker to SQLx 0.9.1. This removes rsa 0.9.10 (RUSTSEC-2023-0071) from `Cargo.lock` and updates libsqlite3-sys to 0.39.0 (RUSTSEC-2026-0459).
