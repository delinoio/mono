---
"delino-i18n": patch
---

Accept every path-safe BCP 47 locale tag that `Intl.getCanonicalLocales` accepts in the language registry, such as `fr-u-ca-gregory`. The registry previously rejected tags with a one-character extension subtag.
