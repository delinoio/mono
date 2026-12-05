# delino-i18n

## 0.1.0

### Minor Changes

- 7e05aea: Show the apps in Korean, Japanese, Simplified Chinese, Spanish, French, German and Brazilian Portuguese in addition to English. Delino Site and Delino Docs serve each language under `/<lang>/` and keep English at the existing routes. Delino Accounts, the OwnSand console and the SandRun console select the stored language or the best match for the browser languages, and show a language menu on every page.

### Patch Changes

- 1cba492: Keep the latest language choice when a catalog is still loading.
- 0781d1f: Markdown reference definitions with an angle-enclosed root-relative destination, such as `[doc]: </guide#start>`, now get the locale prefix and are checked against the document routes like bare destinations.
- a50482d: Show SandCrew Web Push notifications in the console language, even when the console is closed.
- 68d3d02: Run the persistence writes of applied language selections in selection order, so a slower earlier write cannot leave a worker with an outdated language.
- 1995dfe: Keep a newer language selection of another tab when a slow startup persists the effective language for push notifications.
- 37b154b: Translation validation now protects the structure of Markdown links. It rejects a translation that drops the opening bracket of an inline link, turns a link into an image, or changes a reference link so that it no longer resolves to the same destination. It also protects indented and angle-bracket reference definitions, accepts translated link titles, and treats an escaped `](` in prose as text.
- d02ecd8: Reject registry entries whose language tags differ only in case, such as `pt-BR` and `pt-br`, before the tool reads any catalog.
- 2b92665: Reject translation catalogs and state files that are not JSON objects before translating.
- 238bcb3: Reject stray arguments on the argument-free check, logout, models and profiles commands.
- 0f44eeb: A reference-like line that continues a paragraph is now prose, not a link reference definition. The tool no longer adds a language prefix to its path, the source-only route check skips it, and translation validation lets its text change. Definitions that start a paragraph and consecutive definitions keep their route prefixing and destination protection.
- a21ee78: Stop empty Markdown frontmatter at its first closing delimiter so that a later thematic break no longer hides heading-level changes from the translation check.
- 524e7bd: Use English plural rules when a translated plural group falls back to English.
