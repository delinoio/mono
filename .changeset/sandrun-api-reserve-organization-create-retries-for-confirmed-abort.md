---
"@servers/sandrun-api": patch
---

Return the created organization when PostgreSQL confirms the commit of CreateOrganization even if the recovery lookup finds no rows, and ask the caller to retry only when PostgreSQL confirms that the transaction aborted.
