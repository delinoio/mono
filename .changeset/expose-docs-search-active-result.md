---
"delino-docs": patch
"delino-site": patch
---

Expose the active search result to assistive technology in the Docs search dialog. The search box is now a combobox whose `aria-activedescendant` points at the result that Enter opens, and it clears when the results are not valid.
