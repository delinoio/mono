---
"@servers/ownsand-api": patch
---

Wait for a CreateOrganization COMMIT that is still settling before the commit recovery reads the organization row, so a delayed commit returns the original organization instead of an error.
