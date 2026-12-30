# Repository Localization Contract

## Scope

This contract owns the languages and the language selection behavior of the web console of the self-hosted [Gateway](apps-delino-gateway-contract.md) (`apps/gateway/`) and of all web apps and their product modules: `delino-site`, `delino-docs`, `accounts` (`apps/accounts/`), `console` (`apps/console/`), `ownsand-console` (`apps/console/products/ownsand/`), `sandrun-console` (`apps/console/products/sandrun/`), `sandcrew-console` (`apps/console/products/sandcrew/`), `sandflow-console` (`apps/console/products/sandflow/`) and `delidev` (`apps/delidev/`). The [Gateway Cloud console](apps-delino-gateway-cloud-foundation.md) uses the registry and the catalogs of the self-hosted Gateway console together with its own catalogs. The [`delino-i18n` package contract](packages-delino-i18n-foundation.md) owns the catalog format, the translation tool, the ChatGPT integration and the browser runtime.

## Languages

Every app uses English (`en`) as its source language and registers the same target languages, identified by BCP 47 tags, in this menu order: Korean (`ko`), Japanese (`ja`), Simplified Chinese (`zh-Hans`), Spanish (`es`), French (`fr`), German (`de`) and Brazilian Portuguese (`pt-BR`). Right-to-left languages are not registered until the layouts define mirroring. Each app owns its `i18n/locales.json` registry, its `i18n/messages/<lang>.json` catalogs and its `i18n/state.json` or, for a large catalog, one `i18n/state/<lang>.json` per language.

Keep every user-visible text in the source catalog, not in components: headings, labels, buttons, descriptions, empty states, errors shown to users, accessible names and document titles. These stay unchanged and untranslated: product and company names (Delino, DeliDev, OwnSand, Sandrun, SandCrew, SandFlow, Logto, Paddle, GitHub, ChatGPT and other third-party names), identifiers, code, commands, URLs, enum values sent to APIs, values from the server and user content. Error text that a server returns is shown as received. As an exception, an app can show its own catalog text for an error that has a machine-readable reason, as the [OwnSand console](apps-ownsand-console-foundation.md#localization) does for billing errors and placement refusals. Show prepaid balances and usage in credits and payments in USD as the [billing contract](repository-billing-contract.md#credit-display) requires; numbers, dates, credit amounts and currency amounts are formatted with `Intl` for the selected language.

## Form of address

Translations always address the reader in the polite or formal form of the target language, in every app and guide. This also applies to translations that a person or an agent writes by hand.

| Language  | Form                                                                                                                                     |
| --------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| `ko`      | `합니다` endings for statements, `-습니까` or `-시겠습니까` for questions and `-세요` for requests, never `해요`, plain or casual speech |
| `ja`      | `です`/`ます` endings                                                                                                                    |
| `zh-Hans` | `您`, never `你`                                                                                                                         |
| `es`      | `usted`, never `tú`, also in imperatives (`Seleccione`, not `Selecciona`)                                                                |
| `fr`      | `vous`, never `tu`                                                                                                                       |
| `de`      | `Sie`, never `du`                                                                                                                        |
| `pt-BR`   | `você` with the matching imperatives (`Selecione`), never `tu`                                                                           |

Labels, buttons, headings and table fragments can stay noun phrases or infinitives. A sample message that the reader writes to someone else, such as a prompt for an AI agent, keeps its natural form. A new language gets a row in this table, an entry in `packages/delino-i18n/cli/instructions.mjs`, which passes the form to the translation model, and a word in every [glossary](#glossary) entry.

## Glossary

Every app and guide uses one word for one concept in each language. [`glossary.json`](../packages/delino-i18n/cli/glossary.json) owns those words. This also applies to translations that a person or an agent writes by hand, and to UI labels that a guide quotes.

Each entry names the English term (`en`), the English text that it applies to (`match`, a case-insensitive regular expression), the word in every registered language (`terms`) and, where the meaning needs it, a `note`. The translation tool passes the words to the translation model. `delino-i18n check` rejects a variant that the entry lists in `avoid` when the English source matches the term. The [package contract](packages-delino-i18n-foundation.md#command) describes what the check ignores.

To add or change a word, edit the glossary and every translation that uses the old word in the same change. Add an `avoid` variant only when it has no correct use next to the term; list a correct compound that contains it in `allow`. One English word with two meanings has two entries, for example the model usage token and the access token.

## Language selection

### Rspress apps

`delino-site` and `delino-docs` keep English routes at their existing paths. Other languages use `/<lang>/`, for example `/ko/` and `/zh-Hans/`. Rspress owns the language menu, navigation, search and the HTML `lang` attribute, and does not redirect by browser language. Pages live in `docs/<lang>/`; navigation, sidebar and theme texts come from the app catalog. Links between Delino Site and Delino Docs keep the selected language.

A missing URL gets the 404 page of the language of its leading route segment (`/ko/...` shows Korean) and English when no registered language leads; a language name in a later segment does not select a language. Each app builds one 404 page per registered language, so a static host that serves the closest `404.html` answers with the matching language.

The desktop language button names the current language and its purpose. Enter, Space, and pointer activation open the locale links. Escape closes the list and returns focus to the button when focus is inside the control. Both apps use the same patch to the pinned Rspress desktop control. Remove the patch when Rspress provides equivalent keyboard behavior.

The `theme.*` catalog entries originate from the pinned Rspress theme and keep its MIT license. Keep `i18n/NOTICE` and `i18n/RSPRESS-LICENSE` in each Rspress app.

### React apps

`accounts`, `console`, `ownsand-console`, `sandrun-console`, `sandcrew-console`, `sandflow-console`, `delidev` and both Gateway consoles keep their routes unchanged in every language, because sign-in redirect URIs, invitation links and deep links are path-based. The app stores each explicit selection as one [language and generation record](packages-delino-i18n-foundation.md#runtime) under the `localStorage` key `delino.language.selection`. Before the first render, the app uses the registered language from that record. If the record is missing, invalid or names an unregistered language, the app uses the best match for the browser languages, then English (see `matchLanguage` in the package contract). The app shell shows a language menu that lists each registered language by its native label, on signed-in and signed-out pages. `delidev` has the menu in its settings, because its title bar has no room for it on a phone. A selection applies immediately, without a page reload, and is kept in the browser. The source catalog is part of the main bundle; each target catalog is a separate chunk that loads only when selected.

## Translation workflow

Run these commands from the repository root:

- `pnpm i18n:login`: continue with ChatGPT in the system browser and authorize ChatGPT plan usage. `pnpm i18n:login --new` adds a registration and `pnpm i18n:login <profile-id>` reauthorizes and selects one; `pnpm i18n:profiles` lists them.
- `pnpm i18n:models`: list the models available to the account.
- `pnpm i18n:translate [lang]`: generate missing or source-changed translations in every app, two apps at a time. Set `DELINO_TRANSLATION_MODEL` to a model slug from `pnpm i18n:models`; otherwise the first listed model is used. Set `DELINO_TRANSLATION_CONCURRENCY` (1 to 8, default 2) to change the number of concurrent requests per app; a higher value finishes sooner but uses the plan's usage limits faster.
- `pnpm i18n:check`: run the offline check in every app.
- `pnpm i18n:logout`: end the session and clear local credentials.

Console runs each command for the shell and then for every directory under `apps/console/products/`. Each product keeps its own registry, messages and translation state.

Each app also provides `pnpm i18n:check` and `pnpm i18n:translate [lang]` in its directory, and its `test` script runs the offline check, so CI fails when a translation is missing or stale.

To change text, edit the source catalog or the English page, run `pnpm i18n:translate`, review the generated changes and commit them together. To remove text, remove the key or page from the source and remove its translations and state entries explicitly. To add a language, add its `lang` and native `label` to every app registry, define its [form of address](#form-of-address), run `pnpm i18n:translate`, review the generated files and run the app tests. Structural validation cannot establish linguistic accuracy; review translations for meaning and for the [form of address](#form-of-address). A maintainer may correct a generated translation by hand; the tool keeps it until its source text changes.

## Validation

`delino-i18n check` runs in every app `test` script. App unit and e2e tests run in English unless a test selects another language. Local builds do not establish Cloudflare Pages deployment acceptance, and mocked tool tests do not establish real ChatGPT account acceptance; record those checks, the source revision and the commands in pull requests or CI records.

## References

- [delino-i18n project index](project-delino-i18n.md)
- [delino-i18n package foundation](packages-delino-i18n-foundation.md)
- [delino-site foundation](apps-delino-site-foundation.md)
- [delino-docs foundation](apps-delino-docs-foundation.md)
- [accounts web app foundation](apps-accounts-foundation.md)
- [ownsand-console foundation](apps-ownsand-console-foundation.md)
- [sandrun-console foundation](apps-sandrun-console-foundation.md)
- [sandcrew-console foundation](apps-sandcrew-console-foundation.md)
- [Delino Console](apps-console-foundation.md)
- [SandFlow console](apps-sandflow-console.md)
- [delidev foundation](apps-delidev-foundation.md)
- [Delino Gateway web console](apps-delino-gateway-contract.md)
- [Gateway Cloud web console](apps-delino-gateway-cloud-foundation.md)
- [Repository defaults](repository-defaults.md)
