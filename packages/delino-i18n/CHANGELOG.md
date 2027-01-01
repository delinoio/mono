# delino-i18n

## 0.2.1

### Patch Changes

- 3c3e621: Treat a reference definition as ending inside the Markdown block that starts it. A label line whose destination starts another block, such as an HTML block closing tag `</div>`, stays paragraph text, and a title that begins on a later line and would cross a block boundary is dropped while the destination-only definition stays.

## 0.2.0

### Minor Changes

- 6b32813: Use only the saved language record that contains both the language and its generation. If your browser has only the older plain language setting, select your language again. Existing complete records still work.

## 0.1.10

### Patch Changes

- 53d055a: Pass the full Korean form-of-address rule to translation prompts.

## 0.1.9

### Patch Changes

- 68b2ed1: Keep Markdown links within GFM table cells.

## 0.1.8

### Patch Changes

- e01e178: Keep the Console session and the open workspace when the translation of OwnSand, SandRun, SandCrew or Gateway Cloud fails to load. The product keeps its current language and shows a message with a retry action.
- f61d39e: Keep the language that you chose last. A product translation that finishes loading late no longer overwrites a newer language choice that you made in another tab.
- 4d1c0fb: Keep a code span inside a frontmatter `link` value when `delino-i18n` localizes and route-checks the value. Before, the value was written with NUL bytes, checked as a different route or not checked.

## 0.1.7

### Patch Changes

- a1601d9: Match an inline HTML tag against the original Markdown source and keep it inside one table cell. A code span no longer completes an invalid tag, and a tag no longer hides a link in the next cell, so both links are localized and route-checked.
- 4b0908c: Keep two lists apart when a source-only section follows a list item that ends with a fenced or indented code block. The generated page now has the empty HTML comment between the lists, so the second list keeps its start number.
- 605bf9a: Read anchors and tags in frontmatter flow collections. A quoted `link` key after a property is localized, and a bracket or `link:` text inside a decorated quoted string is no longer read as syntax. A flow collection in an explicit value line (`: actions: [{link: /guide}]`) keeps an exact preserved route.
- 6a23d44: Add `useLatestTranslate` to `delino-i18n/react` and use it in the OwnSand, SandCrew and SandRun console modules instead of three local copies. The pages behave as before.

## 0.1.6

### Patch Changes

- bd4edd2: Check translations against a shared glossary, and send the glossary to the translation model.
- 6e624e5: Keep the line after a heading that ends with a link opener such as `[guide](` as plain text. Localization no longer adds a locale prefix to it.

## 0.1.5

### Patch Changes

- f146801: Keep the text of a frontmatter block scalar when a flow collection before it closes directly after a value.
- 52f0aab: Do not treat link-like text in an inline HTML attribute value as a Markdown link.
- a5d347b: Refuse to write a message catalog through a catalog directory that resolves outside the app.
- 8b0d814: Do not treat the dotless `ı` in a Markdown reference label as equal to `i` or `I`.
- 1743a24: Read a marker in a resolved Markdown reference link label as part of the heading anchor, not as an explicit heading ID.
- 20ff96b: Do not read a link-like quoted key inside a plain frontmatter scalar as a `link` field.
- 0954341: Localize and route-check a Markdown link whose leading slash is written as `\/` or as a character reference.
- e6885d5: Keep a saved language selection when a release changes only the letter casing of its registered tag.
- f28f1a9: Tell the translation model to address the reader in the polite form of each language.

## 0.1.4

### Patch Changes

- 0b61a62: Treat a reference-like line whose destination starts with an unclosed angle bracket as paragraph text, so localization and protected-link validation no longer treat it as a link.

## 0.1.3

### Patch Changes

- 340de9e: Tell the translation model to use each code span and link exactly as many times as the source does. In pages with many code spans, the model repeated one to make a sentence clearer. The validation then rejected the page on every run, and the remaining pages were not translated.
- a1e9348: Keep a frontmatter `link` field visible to localization and the offline route check when a plain YAML scalar before it contains a literal quote, such as `description: The symbol shows a single quote '`. Before, the scanner read that quote as the start of a quoted value and skipped every later field, so the link kept its source-language route and an unknown route passed the check. Actual quoted values and Markdown body links behave as before.

## 0.1.2

### Patch Changes

- 803b324: Accept every path-safe BCP 47 locale tag that `Intl.getCanonicalLocales` accepts in the language registry, such as `fr-u-ca-gregory`. The registry previously rejected tags with a one-character extension subtag.
- 8104671: Check own catalog keys and placeholder values with `Object.prototype.hasOwnProperty.call` instead of `Object.hasOwn`, so apps that bundle the runtime render their first screen on iOS 15.0 to 15.3, where WebKit lacks `Object.hasOwn`.
- 4a0e3ee: Answer a sign-in callback request with a malformed target with `400`, and keep the sign-in pending. Before, such a request ended the `login` process and left the `operation.lock` directory behind.
- ef9f7e9: Read an inline link whose destination, title or closing parenthesis continues on the next line of a block quote or list item as a link. The tool now skips the quote markers and list indentation at that line break, so the destination gets the locale prefix, a changed or removed destination fails validation, an unknown route fails the source-only check, and backticks and heading IDs inside such a link are classified as in an unquoted link.
- bbac424: Stop reading a GFM table that is directly followed by `---` or `===` as a Setext heading, so that a faithful translation is no longer rejected for a changed heading structure.
- 1dc9c1f: Keep the token reply out of the `localization_failed` message when a login or refresh cannot read or decode a successful reply. The message is now fixed text, because the JSON decoder error could quote credential values.
- eebcd71: Drop a pending language selection and its queued persistence write in the commit that removes its provider, not only after React runs the provider's passive cleanup. A load that resolves in between no longer changes the document language, the saved preference or the persistence callback of a replacement provider. A provider that a Suspense boundary only hides keeps its pending selection.
- 7b666b0: Deliver the `translations_up_to_date` status line to captured standard output when `translate` has no work. A forced exit could discard the line on a slow pipe while the command reported success.
- dc4ffe7: Pair backticks in frontmatter only within one YAML value. A backtick in one value and a backtick in another no longer hide the `link` field between them, so the link gets the language prefix and the source-only route check rejects an unknown route.
- ae1a0a4: Stop `translate` before it sends a request when a generated page would be written outside the app, for example through a linked `docs/` directory.
- eebcd71: Store the selected language and its generation as one `localStorage` record (`<storageKey>.selection`), so a failed write cannot pair an older language with a newer generation. Startup and the queued persistence re-read read both values together. The plain language key stays as a best-effort mirror, and the plain language with the numeric `<storageKey>.generation` of earlier versions still loads when no valid record exists.
- bf3a385: Stop `check` and `translate` from appearing to hang on a Markdown page whose link label wraps over many indented or quoted lines. Scanning such a label took exponential time; it now grows with the length of the page, with the same results.
- 3f99754: Keep the latest selected notification language when the preference writes of two tabs overlap, also when both selections get the same generation.
- 49558bf: Treat a reference-like line whose bare destination has an unmatched unescaped parenthesis, such as `[guide]: /guide)`, as paragraph text. The tool no longer localizes or route-checks it, as CommonMark renders it as prose.
- d353370: Localize, protect and route-check a reference definition that follows another definition and is indented by four or more columns or by a tab.
- ae1a0a4: Reject a symbolic link at a documentation root (`docs/<lang>/`) as a translation input, as `check` and `translate` already do for links below it.
- b97298f: Read a double-quoted YAML frontmatter `link` value by its decoded text, so an absolute link whose leading slash is a YAML escape (`"\/guide"`, `"\x2fguide"`) is localized and route-checked like the literal spelling.
- fbefee0: Treat a reference definition or inline link whose title holds a blank line as paragraph text, as the Markdown parser does. The tool no longer localizes its destination, and it now localizes, protects and route-checks the links that follow it.

## 0.1.1

### Patch Changes

- 7e04cad: A line that holds one whitespace-free URL is now compared whole, so a changed path or query after Unicode punctuation such as `。` in the URL is rejected. A URL followed by prose punctuation or text keeps the previous behavior.
- 2eb03c0: Accept letters of either case in the primary subtag of a registry language tag such as `PT-BR`. The written spelling is kept for catalog and route paths.
- 2eb03c0: Allow `plural()` calls on a `Translator` that was built without explicit keys, which the wide `string` key type rejected at compile time. An explicit key union still rejects unknown plural groups.
- 2eb03c0: Match Markdown reference labels with CommonMark case folding and whitespace collapsing, so labels such as `STRASSE` and `Straße` resolve to one definition in the generator and the check.
- 2eb03c0: Compare the keys of a frontmatter mapping as a set, so a translated page that lists `description` before `title` no longer fails with `Translation changed protected frontmatter fields`.
- 2eb03c0: Skip YAML block scalar bodies when scanning frontmatter `link:` fields, so a `link:` line inside a literal or folded `description` is no longer route-checked or rewritten with a locale prefix.
- 9ed3d9e: Read only the selected language's catalog in `delino-i18n translate <lang>`, so a malformed catalog of another language no longer blocks a targeted run.
- 2eb03c0: Keep one blank line where a source-only section is removed from the translation projection, so a paragraph before it and `---` after it no longer join into a setext heading.
- 2eb03c0: Keep `logout` successful when the remote token revocation fails or is not confirmed: the local credentials are cleared, one warning is printed and the command exits with code 0. The account lock wait now uses a monotonic clock.
- 2eb03c0: Treat a backtick in a reference definition title or in a quoted inline HTML attribute as literal text, so it no longer pairs with a real code span and removes that span from the protected ranges.
- 2eb03c0: Skip a link reference definition that only image references use, such as `[logo]: /icon.svg`, when localizing or route-checking destinations, so an asset path no longer fails with `Unknown document route`.
- ebd9b31: Treat the outer destination of a link that contains another link as literal text, so route localization and the protected-link check no longer rewrite or protect it.
- e46a358: A frontmatter `link` value on the line after its key now gets the locale prefix and the document route check in every layout: with CRLF line endings and a following field, and inside a flow mapping. An unknown route in these layouts now fails with the offline diagnostic instead of passing.
- 2eb03c0: Pair Markdown code spans within one GFM table cell, so an unmatched backtick in a cell no longer pairs with a backtick in the next cell and the real code span stays protected.
- 2eb03c0: Protect a code span after an angle-bracket autolink whose destination holds a backtick. The scanner now skips the whole autolink, so `validateTranslation` rejects a translation that changes that code span.
- 2eb03c0: Protect email autolinks and URI autolinks of any scheme, such as `<support@example.test>` and `<tel:+15550100>`, so generation and `check` reject a translation that changes, drops or duplicates them.
- 6556ba0: Read a doubled quote in a single-quoted YAML `link` value as an escaped quote, so the route check and the locale prefix see the whole route.
- 2eb03c0: Recognize link reference definitions at any list item depth, such as after a wide ordered marker (`10. `) or inside a nested list item, so the tool protects them, adds the language prefix to their routes and checks their routes.
- 2eb03c0: Recognize link reference definitions after a block quote or list marker and definitions with a multi-line label, so the tool adds the language prefix to their routes and rejects a changed destination.
- 6556ba0: Resolve a Markdown link destination with backslash escapes, character references or a literal `%` to its document route, so English-only routes keep their spelling without a locale prefix, source-only validation accepts them, and a lone `%` no longer fails the tool.
- 2eb03c0: Fix three Markdown scanner mistakes: a link no longer pairs across blocks, a thematic break after a reference definition is no longer a Setext heading, and a line of backticks inside a raw `<pre>` block no longer opens a fence.
- 2eb03c0: Treat a fence marker line inside an HTML block of type 3 to 7 as HTML content, so it no longer swallows the real code block after the HTML block and translation validation protects that block.
- 2eb03c0: Treat a line such as `[guide]: /guide incidental prose` as prose, not a link reference definition, so the tool no longer protects, localizes or route-checks it.
- 1c21145: Reject an English page whose document route equals the route of a generated locale page, such as `ko/index.md` and the generated Korean home `/ko`, so `check` and `translate` fail with `Duplicate document route` that names both pages instead of merging the routes silently.
- 29abac1: Treat a `{#id}` heading marker inside emphasis, strong emphasis, strikethrough or an inline link or image label as part of the generated anchor, so translation generation and `check` reject a translation that moves an explicit heading ID into such a span.
- 4f6f13a: Keep the persistence write of the applied language when a later language selection fails to load its catalog.
- 7236339: A GFM footnote definition such as `[^1]: See the guide.` is now prose, not a link reference definition. The tool no longer protects its first word as a destination or adds a language prefix to it, the source-only route check skips it, and translation validation lets its text change. Links inside the footnote text keep their protection.
- d09790e: Keep the latest language selection of any tab in the push notification language when queued writes overlap.
- 940be27: A frontmatter `link:` value on the line after a block key, indented deeper than the key and optionally after a comment, is now a document route. The tool adds the language prefix to a plain or quoted route there and the source-only route check rejects an unknown one, as for a value on the key's line. A block scalar or nested mapping under the key stays unchanged.
- 19692d9: A link reference definition without a title now covers the spaces and tabs that end its line. An adjacent definition on the next line after such whitespace is now a definition too, so the tool adds the language prefix to its destination and translation validation protects it.
- 4f6f13a: Resolve a pending language selection whose catalog load fails after its provider unmounted, as the contract states.
- baf6122: Keep the latest explicit language selection as the language of push notifications when tabs write it out of order.
- 956d5f7: A Markdown-shaped string in YAML frontmatter, such as a link inside a quoted `description`, is no longer given a language prefix or route-checked. Only the document body is scanned for Markdown routes, while YAML `link` fields still localize.
- 3291d2f: The text of an HTML comment is no longer scanned for links. A link-like text, reference definition or autolink inside a comment is not protected, route-checked or given a language prefix, so a translation can change it, while a real link next to the comment keeps all three.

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
