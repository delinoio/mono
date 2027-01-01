---
"@apps/console": patch
---

Validate organization names in Console with the Accounts API rule of 1 to 100 Unicode code points after trimming, so blank or overlong names are explained at the field instead of sent when creating or renaming a team.
