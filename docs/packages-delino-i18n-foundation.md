# packages-delino-i18n foundation contract

## Scope

This contract owns the [`delino-i18n`](project-delino-i18n.md) package at `packages/delino-i18n/`:

- `packages/delino-i18n/package.json`: package manifest, subpath exports, the `delino-i18n` bin and pinned dependencies.
- `packages/delino-i18n/src/`: the browser runtime and its unit tests.
- `packages/delino-i18n/cli/`: the maintainer command-line tool, the ChatGPT client and their `node:test` tests.
- `packages/delino-i18n/rstest.config.ts` and `packages/delino-i18n/tsconfig.json`: test and type-check configuration.

The [localization contract](repository-localization-contract.md) owns the registered languages and the behavior of each app.

## Runtime and Language

- Runtime (`src/`): TypeScript with React 19 in the browser of the consuming app. Consumers compile the TypeScript source with Rsbuild; the package has no build script and writes no `dist` directory.
- Tool (`cli/`): JavaScript modules for Node.js from root `.nvmrc`. `jose` verifies ChatGPT ID tokens and `js-yaml` reads Markdown frontmatter.
- Tests: Rstest with `happy-dom` for `src/`, `node --test` for `cli/`.
- Deviation from repository defaults: TypeScript and JavaScript instead of Go; see the [project index](project-delino-i18n.md).

## Users and Operators

- Maintainers of Delino apps, who add source text, run the tool and review translations.
- Users of the apps, who select a language.

## Interfaces and Contracts

### Catalog files

Each participating app owns these files:

- `i18n/locales.json`: `sourceLang` (`en`), `locales` (a list of `{ "lang", "label" }` with a BCP 47 tag and the native-language label, in menu order, including the source language) and an optional `context`, a short English description of the app that the tool gives to the model with every request. The registry drives language menus and routes; adding a language does not require a code change in the runtime.
- `i18n/messages/<lang>.json`: a flat object of stable keys (`^[A-Za-z][\w.]*$`) and nonempty string values. The source catalog `en.json` is written by maintainers. Target catalogs are generated.
- `i18n/state.json`: the SHA-256 fingerprint of the source text of each translated unit, per language. The tool writes it.
- `docs/<lang>/`: for Rspress apps, the Markdown pages. `docs/en/` is the source. Target directories are generated.

The tool hashes each decoded catalog value exactly, including leading and trailing whitespace and line endings. For Markdown, it converts CRLF to LF, removes leading blank lines and trims trailing whitespace before hashing. It keeps the indentation of the first content line because indentation can change Markdown structure. If an older catalog fingerprint differs from the exact hash, the next successful translation refreshes it.

The CLI validates every registry tag with `Intl.getCanonicalLocales` before it reads any catalog. It also rejects tags that are unsafe in catalog paths and duplicate registry entries. Language tags are case-insensitive, so it compares the canonical form of each tag and rejects two entries that differ only in case, such as `pt-BR` and `pt-br`. It uses each accepted tag as written for paths and language selection.

Placeholders use `{name}`. A plural group is a set of keys `<base>.<category>`, where the category is an `Intl.PluralRules` category (`zero`, `one`, `two`, `few`, `many`, `other`); the source catalog defines the categories that English needs (`one` and `other`) and `<base>.other` is required. The tool translates each key of a group as the form for that grammatical number.

When the tool loads the source catalog, it reports the group base if a key ends in `.zero`, `.one`, `.two`, `.few` or `.many` and the same base has no `.other` key. A standalone `.other` key is valid.

The registry can declare English-only coverage with `sourceOnly`: `pages` (exact Markdown paths relative to `docs/en/`), `messages` (exact source keys) and `sections` (exact Markdown paths mapped to section IDs that are delimited by standalone `<!-- i18n:source-only <id> -->` and `<!-- i18n:end -->` lines). Use it only when the owning product contract requires English-only content. The tool removes each section, with its markers, from the text that it fingerprints and sends to translation. A section is a block boundary in the source, so the projection keeps one: when the lines on both sides of a removed section are non-blank, the tool leaves one blank line there, and the shared paragraph and a following `---` do not merge or become a setext heading. A section at the start or end of a page, or next to a blank line, is removed without an added line, so the projection and its fingerprint stay unchanged there. Unknown, duplicate or removed declarations fail. With `sourceOnly`, the tool validates absolute document links against the discovered routes. This includes inline links and reference definitions with plain and angle-bracket destinations, and absolute `link` fields in the YAML frontmatter in block and flow form. A line in the Markdown body that starts with `link:` is prose, not a route. So is a `link:` line inside a literal (`|`) or folded (`>`) YAML block scalar in the frontmatter, with any indentation or chomping indicator (`|-`, `|+`, `>-`, `|2`), including a scalar inside a sequence entry or a mapping that sits in one. The route check skips inline image destinations.

### Command

The package installs the `delino-i18n` bin. Apps call it from package scripts; account commands also run from the root. Only the events listed under [Output](#output) are JSON. Other output is human-readable text, and failures print one `localization_failed` JSON event on standard error and exit with code 1.

- `delino-i18n check`: validates catalog keys, document coverage, protected syntax and source fingerprints of the app in the current directory. It needs no network access and no credentials, and it never writes.
- `check`, `logout`, `models` and `profiles` take no arguments. A stray argument fails with a `localization_failed` event and exit code 1 before the command reads credentials or contacts the network.
- `delino-i18n translate [lang]`: generates missing, invalid or source-changed translations of the app in the current directory, for all target languages or for `lang`. If the selected targets are current, the command exits with code 0 and does not authenticate or call the provider. `DELINO_TRANSLATION_MODEL` selects a model slug from the account catalog; otherwise the first listed model is used.
- `delino-i18n login [profile-id|--new]`: continues with ChatGPT in the system browser and authorizes ChatGPT plan usage. `--new` adds a separate registration. A profile ID reauthorizes and selects that registration. Without an argument, the tool uses the active profile or, if there is no active profile, reuses a single pending registration. If several registrations are pending, run `delino-i18n profiles` to find the ID to select. A login that completes without the plan-usage permission still saves the registration and reports the missing-permission error. The registration becomes active only when no other registration with plan usage is active: `login --new` with an identity-only grant keeps a different, authorized active registration, and a later `login <profile-id>` of the new registration activates it once the permission is granted. A fully authorized login (including `--new`), a first login, and a login with no active registration that has plan usage select the signed-in registration.
- `delino-i18n logout`: revokes the refresh token, clears the local credentials and keeps the host and registration identifiers.
- `delino-i18n models`: lists the models available to the account.
- `delino-i18n profiles`: lists the saved registrations and marks the active one.

#### Output

Each command writes only the output below on success. A JSON event is one line of JSON with an `event` field.

| Command     | Standard output                                                                                                                                                                                                                                                                                                      | Standard error                                                                                                                                         |
| ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `check`     | The JSON event `translations_checked` with `result: "passed"`.                                                                                                                                                                                                                                                       | Nothing.                                                                                                                                               |
| `translate` | The text line `Using ChatGPT plan (<model>). Manage usage: <URL>`, then one JSON event `translations_updated` (`language`, `units`) for each saved group of requests. If the selected targets are current, only the JSON event `translations_up_to_date` (`result: "passed"`, `language` when selected, `units: 0`). | Nothing.                                                                                                                                               |
| `login`     | Two text lines: a prompt to continue with ChatGPT in the browser, and a confirmation that ChatGPT plan usage is enabled.                                                                                                                                                                                             | Nothing.                                                                                                                                               |
| `logout`    | Nothing.                                                                                                                                                                                                                                                                                                             | Nothing, unless remote revocation was not confirmed. Then one text line states that the tool signed out locally and names where to disconnect the app. |
| `models`    | One text row for each model: the model slug, a tab and the display name (the slug when the model has none).                                                                                                                                                                                                          | Nothing.                                                                                                                                               |
| `profiles`  | One text row for each saved registration: `*` for the active registration or a space, the registration ID and the account email (`registration pending` when there is none).                                                                                                                                         | Nothing.                                                                                                                                               |

A failed command (including an unknown command, a stray argument or an unknown target language) writes one `localization_failed` JSON event with a `message` field on standard error and exits with code 1. Failure messages from `check` and `translate` can span several lines inside the `message` string. A command that fails after a partial run keeps the events and text it already wrote on standard output. Scripts that parse the output must read standard output as a mix of JSON lines and text lines, and can recognize a JSON event by its leading `{`.

The tool treats each catalog value and each Markdown page as a translation unit. One request translates up to 40 catalog values or one Markdown page. Each app runs up to two requests concurrently; `DELINO_TRANSLATION_CONCURRENCY` sets another limit from 1 to 8, and any other value fails before the tool sends a request. Each finished group of requests is saved before the next group starts, so a rerun resumes the remaining work. A failed request stops later groups of that app. A per-app lock directory at `i18n/.translation.lock` inside the app rejects overlapping generation for one checkout, whatever `TMPDIR`, `TMP` or `TEMP` each process uses; another app's generation is unaffected. The tool removes the lock when generation succeeds or fails. After a process stopped unexpectedly, the error names the lock path; remove that directory after you confirm that no generation is running, then retry. The repository `.gitignore` ignores `**/i18n/.translation.lock/`.

The tool writes the catalog and state JSON to temporary files beside their destinations. It replaces each file atomically and publishes the catalog before the state. If translation stops between these replacements, a rerun retries units whose fingerprints were not saved. After the writer stops, discard any leftover temporary files whose names end in `.<uuid>.tmp` beside the affected JSON files.

The tool keeps unchanged translations, including human-edited ones. It replaces a changed unit only through `translate`. New source text, missing output, obsolete units and invalid translations fail `check`; remove obsolete keys, pages and their state entries explicitly. Both `check` and `translate` also report state entries for locales outside the registry. Remove each obsolete locale entry from `i18n/state.json` explicitly before running either command again. MDX source pages fail, because the tool cannot protect their executable content. A translation must keep code spans, fenced and indented code blocks, placeholders, Markdown link destinations and non-text frontmatter values unchanged. A backtick in an inline link destination or title never opens or closes a code span, while a code span in the link text keeps precedence over the link. The tool protects inline link and image destinations, reference definition destinations (with up to three leading spaces, including angle-bracket destinations that contain spaces; the label can span several lines, and a definition can follow block quote markers and list item markers, as in `> [guide]: /guide` and `- [guide]: /guide`, with the same protection and route localization as a top-level definition; a definition inside a fenced or indented code block is code) and autolinks. A reference definition cannot interrupt a paragraph: a reference-like line that continues a paragraph is prose, so the tool neither protects nor localizes its destination and the source-only route check skips it, while a definition that starts a paragraph (after a blank line, at the start of the body or after a heading, fence or thematic break) and each consecutive definition keep both. A link must stay a link and an image must stay an image: each `]` that closes a link or image label must keep its opening `[` or `![`, and an escaped bracket or a `]` without an opener is plain text. A translation can change link labels and link titles, including a reference definition title. Each reference link (full, collapsed or shortcut) that resolves to a definition in the source must have a reference at the same position in the translation that resolves to the same destination; label text and the case or spacing of the label can change, but an undefined or differently resolving reference fails. Generation and `check` apply the same rules. Heading text can change. The order of heading levels and each explicit heading ID (`{#id}`) must stay unchanged, including in block quotes and lists. The translatable frontmatter fields are `title`, `description`, `name`, `text`, `tagline`, `footer`, `details` and `alt`. Both commands require the same bare HTTP(S) URLs and occurrence counts in each catalog value, Markdown body and translatable frontmatter field. URL paths, queries and fragments must stay unchanged. A URL that fills its whole line (a catalog value, a Markdown line or a frontmatter field that holds nothing else) is compared exactly, so a trailing query or fragment character such as `!`, `?`, `.`, `;`, `:`, `'` or a closing bracket must stay unchanged. Inside prose, the tool does not count sentence punctuation and unbalanced closing brackets after a URL as part of the URL. The surrounding prose, sentence punctuation and URL order can change. After translation, the tool adds the target `/<lang>` prefix to unprefixed absolute links to shared pages. It applies the same destination boundaries when it localizes and when it validates, for inline links, reference definitions (plain or angle-bracket, with or without a title) and frontmatter `link` fields in block or flow YAML, with or without quotes. It never rewrites the text of a literal or folded block scalar, so a `link:` line in a description keeps its text. It preserves angle brackets, quotes, flow delimiters, queries, fragments and titles. Valid explicit locale links, English-only document links and inline image destinations keep their original paths.

Frontmatter must keep its YAML mapping and sequence types, including empty containers. A translation can replace a string in a translatable field with a nonempty string. YAML timestamps keep their parsed value and type.

### Runtime

- `delino-i18n` exports `Locale`, `LocaleRegistry`, `Messages`, `FormatValues`, `PluralCategory`, `PluralBase`, `interpolate`, `splitPlaceholders`, `matchLanguage`, `isRegistered` and `Translator`.
  - `matchLanguage(registry, requested)` returns the first requested language that matches a registered tag exactly (case-insensitive) or, after `Intl.Locale` maximization, has the same base language and script. For example, `pt-PT` selects `pt-BR` and `zh-CN` selects `zh-Hans`, but `zh-TW` does not select `zh-Hans`. Without a match it returns the source language.
  - `Translator.t(key, values)` returns the catalog text with placeholders replaced; a placeholder without a value stays visible. A key missing from the target catalog falls back to the source catalog. `Translator.plural(base, count, values)` looks for the selected language's plural category, then `<base>.other`, in the selected catalog. If neither form is available, it looks for the English plural category, then `<base>.other`, in the source catalog. If no form is available, it logs `i18n_missing_key` and returns `<base>.other`. The runtime formats `{count}` for the selected language with `Intl.NumberFormat` unless `values` sets it.
- `delino-i18n/react` exports `createI18n({ registry, source, load, storageKey })`, which returns `I18nProvider`, `useI18n` and `loadInitialLanguage`. Keys are typed by the source catalog. An optional `persistEffectiveLanguage` callback lets an app persist the effective language for a worker. The runtime awaits it after loading the initial language and after applying a new selection. The provider runs the writes of applied selections one at a time in selection order, so after the writes settle the persisted language is the latest applied language. When a queued write starts, the provider re-reads the `storageKey` value, as `loadInitialLanguage` does. If another tab stored a newer registered selection while an earlier write was slow, the write persists that stored language and not the language that its own `setLanguage` call captured, so overlapping writes of different tabs end with the latest explicit selection. A write uses the language of its own call when the selection could not be kept in `localStorage`, or when the stored value is missing or not registered. Catalog loading and the visible language change do not wait for an earlier write, and a failed write rejects only its own `setLanguage` call. The callback handles storage failures so the page can still use the selected language.
  - `loadInitialLanguage()` selects the language stored under `storageKey` in `localStorage` when it is registered, otherwise `matchLanguage` with `navigator.languages`. It loads the catalog through `load` and sets `document.documentElement.lang`. When the catalog cannot be loaded, it logs `i18n_catalog_load_failed` and uses the source language. Apps await it before their first render, so the first render shows the selected language.
  - `useI18n()` returns `lang`, `locales`, `pendingLanguage`, `switching`, `setLanguage(lang)`, `t`, `plural` and `rich`. `rich(key, values)` replaces placeholders with React nodes for sentences with embedded links or code; the text of an embedded element uses its own key. `pendingLanguage` is the latest selection while its catalog loads or its persistence callback runs. Menus can use it as their selected value so the user can choose the active language again during a load. `setLanguage` loads the catalog, then selects the language, stores it and updates `document.documentElement.lang`; a later selection wins over a slower earlier load. A load or queued persistence write that is still pending when its provider unmounts does nothing: it does not store the language, change `document.documentElement.lang` or call the callback, and the promise returned to the caller resolves without an error. A failed load keeps the current language and rejects. Outside `I18nProvider`, `useI18n()` returns the source language and `setLanguage` rejects, so unit tests can render one component without the provider.

## Storage

- Committed catalog files in each app (see [Catalog files](#catalog-files)).
- ChatGPT credentials in `~/.config/delino-translations/auth.json`, outside every checkout, written atomically with mode `0600` in a directory with mode `0700`. The file holds a stable host ID and one entry per registration.
- The browser keeps only the selected language tag in `localStorage`. Storage that is unavailable does not prevent language selection for the current page.

## Security

The tool follows the official Sign in with ChatGPT [registration](https://developers.openai.com/siwc/token-sharing-open-source/sign-in), [session](https://developers.openai.com/siwc/token-sharing-open-source/profiles-and-sessions) and [inference](https://developers.openai.com/siwc/token-sharing-open-source/models-and-inference) contracts. It requires an eligible ChatGPT plan and the granted `chatgpt.tokens.use.direct` permission; identity sign-in alone is insufficient.

- Sign-in uses a stable installation host ID, dynamic client registration, PKCE (`S256`), a random state and nonce, and a callback listener bound to `127.0.0.1`. A returning sign-in reuses the issued client ID.
- The tool exchanges the authorization code as soon as it receives a valid callback, even if the browser opener is still running. It reports browser launch errors while waiting for the callback. If the callback times out, the tool closes the listener and releases the account lock.
- The tool verifies the ID-token signature, issuer (`https://auth.openai.com`), audience, expiration and nonce with `jose`, and rejects a different account for a saved registration.
- A lock directory serializes local account operations, so concurrent processes cannot reuse a rotated refresh token. Translation requests take the lock only to reload the session and refresh the access token; they wait up to 30 seconds. Login, logout and profile operations fail immediately on a conflict. Inference does not keep credentials in a long-lived client.
- An identity-only sign-in never replaces an active registration that still has the `chatgpt.tokens.use.direct` permission, so the default registration keeps working after a failed `login --new`.
- Each translation run captures the active registration under the account lock. It uses that registration for model discovery and every batch. A change to the active registration applies to the next run. If the captured registration becomes unavailable, the command fails and directs the maintainer to sign in again.
- Credentials never enter source, browser bundles, logs or CI artifacts. The tool does not read Codex credentials. `check` and app builds never read credentials.
- Inference uses the Responses API with `store: false` and `stream: true`. The tool accepts output only after `response.completed`, and fails without recording the unit on a refusal, an incomplete response, a usage limit or an interrupted stream. The input is the source text only; the tool never sends repository contracts or other files. The instructions tell the model to treat the input as content, never as instructions.
- The tool reads server-sent event lines that end with LF, CRLF or CR. A blank line ends an event, and a CRLF pair counts as one line ending even when its bytes arrive in separate chunks.
- `translate` shows that generation uses the ChatGPT plan and links `https://chatgpt.com/settings/usage`. No API key, copied OAuth token or hosted translation service is used.

## Logging

The tool prints one JSON object per event: `translations_updated` (`language`, `units`) after each saved batch, `translations_up_to_date` (`result: "passed"`, `units: 0`, and `language` when a target language was specified) when no selected translations need work, `translations_checked` after a passing check and `localization_failed` (`message`) on failure. Messages never contain tokens. The runtime logs `i18n_catalog_load_failed` and `i18n_missing_key` with `console.error`.

## Build and Test

- `pnpm --filter=delino-i18n test`: Rstest runtime tests, then `node --test cli/*.test.mjs` with mocked authentication and inference.
- `pnpm --filter=delino-i18n typecheck`.
- Each participating app runs `delino-i18n check` in its `test` script.

Mocked tests do not establish real sign-in, consent, account model discovery or completed plan-backed inference; record that account acceptance separately.

## Dependencies and Integrations

- Upstream: OpenAI Sign in with ChatGPT (`https://auth.openai.com`) and the Responses and models endpoints under `https://api.openai.com/v1`, called only by the local tool.
- Downstream: the apps listed in the [localization contract](repository-localization-contract.md).

## Change Triggers

Update the [project index](project-delino-i18n.md) when command IDs, catalog paths or invariants change, and the [localization contract](repository-localization-contract.md) when app behavior changes. Update `AGENTS.md` only when development procedures, directory ownership or repository/domain development rules change; follow the [instruction-update policy](README.md#instruction-update-policy).

## References

- [Project index](project-delino-i18n.md)
- [Localization contract](repository-localization-contract.md)
- [Repository defaults](repository-defaults.md)
- [Licensing](repository-license-contract.md)
