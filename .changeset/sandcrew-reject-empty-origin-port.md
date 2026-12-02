---
"sandcrew-console": patch
---

The SandCrew console build and development server now reject a `PUBLIC_API_ORIGIN` or `PUBLIC_LOGTO_ENDPOINT` that has a colon with no port, such as `https://example.invalid:`. Before, the URL parser dropped the colon and the console silently used the default port of the scheme. Remove the colon or add the intended port.
