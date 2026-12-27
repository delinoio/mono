---
"@apps/accounts": patch
"@apps/ownsand": patch
"@apps/sandcrew": patch
"@apps/sandrun": patch
"@servers/ownsand-api": patch
"@servers/sandcrew-api": patch
---

Run browser tests for Accounts, OwnSand, SandCrew and SandRun against each console's API and an isolated Postgres database. Share the test runner and reuse the Accounts and SandRun fixtures outside Go tests.
