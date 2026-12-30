---
"@servers/accounts-api": minor
"@servers/ownsand-api": minor
"@apps/accounts": patch
"@apps/lino": patch
"@apps/console": patch
"@console/ownsand": patch
"@apps/delino-docs": patch
"@delino/accounts-protos": patch
"@delino/ownsand-protos": patch
---

Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.
