---
"@apps/console": patch
"@apps/delino-docs": patch
"@console/ownsand": patch
"@delino/ownsand-protos": patch
"@servers/ownsand-api": patch
---

OwnSand suspends an organization immediately when it removes another billing link less than 30 days after the last removal. The first unlink still gives a paying organization 72 hours to link a paying account, and an ownership transfer follows the same rule.
