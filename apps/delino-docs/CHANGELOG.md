# @apps/delino-docs

## 0.5.18

### Patch Changes

- 70dad84: Require host opt-in for permanent Codex command prefix approvals. Show the full prefix and explain that the rule allows extra arguments across all Codex sessions and projects.
- 847b52b: Update the BYOA guides for `byoa` 0.3.1.
- e05e293: Skip scheduled SandFlow starts while an earlier run of the same workflow is unfinished. Existing paused or waiting runs block their workflow's schedule until they finish or are cancelled. Workflow responses include the last skip time and total skip count. The SandFlow guide explains how skips affect scheduled, manual, and event starts.
- Updated dependencies [e61e86e]
- Updated dependencies [cdc13e8]
- Updated dependencies [7e24c2d]
- Updated dependencies [26f0930]
- Updated dependencies [86e8c4c]
- Updated dependencies [98dae2e]
- Updated dependencies [94e8349]
- Updated dependencies [8771090]
  - delino-ui@0.0.14

## 0.5.17

### Patch Changes

- 61841e8: Update getting-started, accounts and billing, Lino and DeliDev documentation and polish Korean copy.
- 83dfa8d: Update outdated Gateway guide pages across all locales, polish Korean Gateway guide translations, and align Gateway operator READMEs with current CLI behavior.
- 65066ca: Describe queued OwnSand sandboxes, and update the Delino CLI and MCP guides for the SandCrew and SandFlow commands and server options.
- 5c3a6cc: Update OwnSand CLI, sandboxes, warm pools, Windows Arm64, Go SDK and troubleshooting guides and polish Korean copy.
- 7876ef8: Update SandFlow, SandRun, SandCrew and BYOA documentation and polish Korean copy.
- Updated dependencies [f3484e4]
- Updated dependencies [c304386]
- Updated dependencies [b252e72]
- Updated dependencies [fce5045]
- Updated dependencies [424bbed]
- Updated dependencies [2ce3358]
- Updated dependencies [b442c5e]
  - delino-ui@0.0.13

## 0.5.16

### Patch Changes

- Updated dependencies [f2f39fe]
  - delino-ui@0.0.12

## 0.5.15

### Patch Changes

- fd7526d: Correct the sign-out recovery steps and clarify two billing sentences in the accounts and billing guides.
- 656e24e: Remove the outdated SandRun connection check from the Lino computer setup guide and move the rate limit advice back next to the steps it applies to.
- 1074bfe: Update the Delino Gateway guides: the Usage label for records without a value, how to change the listed order of a pool, when `setup --issue-key` refuses a stored key, and the stored data checks before an upgrade.
- fd7526d: Correct the Korean particles that follow the product name Paddle.
- 0bfdb59: Update the OwnSand guides for device enrollment in Delino Console, billing links in Delino Accounts, ownership transfer and released agent behavior.
- 7d14153: State Go 1.26.1 as the minimum Go version in the OwnSand guides that build from source.
- 7422914: Clarify which OpenAI Codex credential an organization can share, and use the console's Delete session label in the SandCrew guides.
- 7422914: State in the SandFlow guides that a request ID must be a lowercase UUID v7, that only goal workflows receive memory, and that a TypeScript module must start with its default export.
- 7422914: Document how to retry dev session creation without creating a second session in the SandRun CLI, MCP server and Go SDK guides.
- ab9b0b4: Replace the separate SandRun and Gateway MCP servers with `delino mcp`. Register one client entry and use `search` and `execute` to discover and combine operations in JavaScript. Remove old manual entries when upgrading.
- Updated dependencies [4579124]
- Updated dependencies [eaee1cd]
- Updated dependencies [01a3031]
- Updated dependencies [621c3b3]
  - delino-ui@0.0.11

## 0.5.14

### Patch Changes

- 38d772a: Run `ownsand-agent enroll` in a terminal and approve the device in Delino Console from another computer or phone. Use `--browser` over SSH without a terminal. For unattended installations, pipe a token to the command or use `--token-file`.
- Updated dependencies [8142a9b]
  - delino-ui@0.0.10

## 0.5.13

### Patch Changes

- c2b47f0: Link OwnSand, SandRun, SandFlow and Gateway Cloud together in Delino Accounts. Existing links keep their payer. To add a missing service, link the organization again. If different accounts pay for the services, unlink the other account first. Directory organizations can no longer change billing through the OwnSand link RPCs. OwnSand checks active approvals in batches so a slow scan of individual organizations does not interrupt paid work.

## 0.5.12

### Patch Changes

- 4e7d68e: Update the BYOA guides for `byoa` 0.3.0.
- 82a5c82: Remove organization creation, deletion, ownership transfer and membership management from OwnSand and SandRun. Use Delino Console to manage teams and invitations. Remove manual OwnSand link setup from SandRun scripts. SandRun uses the same organization without an OwnSand API key. The hosted APIs return `unimplemented` for retired RPCs.

## 0.5.11

### Patch Changes

- e50ca90: Require the recovery launcher for Windows services. Remove `service migrate` and reject direct agent service commands before setup changes the installation.
- cc3e1b9: SandCrew excludes organization Codex sign-in files from credential lists and bridge starts. Save a personal sign-in file or set a shared API key before starting a new session.
- Updated dependencies [fbc6d36]
  - delino-ui@0.0.9

## 0.5.10

### Patch Changes

- 1c6ef35: Show ACP execute tool working directories and warn when they are outside the run directory.
- 8fac207: Update the BYOA guides for `byoa` 0.2.6.
- 4318853: Document that `backup.create` requires both `view` and `manage_keys` in the access guide, CLI reference and backup guide. Explain how to replace a backup service account and update the automation token.
- c30e081: Limit repeated password sign-in, invitation acceptance and recovery attempts, reserve separate key derivation capacity for authorized backups, and document trusted proxy configuration.
- 05fe056: Reject unpriced request service tiers before dispatch. Turn off client fast mode if it requests `fast` or `priority`.
- f4d5c92: Clarify webhook signature verification and deduplication by the signed event ID.
- 31ea646: Open subscription checkout with Paddle.js on Delino Accounts and allow Paddle invoice PDFs in DeliDev. Set the public DELINO_ACCOUNTS_PADDLE_CLIENT_TOKEN repository variable before deployment and use the same Paddle environment as Accounts API.
- fcb3488: Update the billing and getting-started guides for linked SandRun, SandFlow and Gateway Cloud billing, including the account deletion and team transfer requirements.
- fcb3488: Correct awkward Korean wording in the account, billing and getting-started pages, and match the Chinese and Portuguese link titles to their page headings.
- d61a5d6: Add the working directory of commands and the Windows directory checks of newer BYOA versions to the BYOA guides, and fix a repeated sentence and Korean wording.
- d7339db: Update the Delino Gateway guides: hosted request charges and first workspace setup in Gateway Cloud, and behavior that changes after version 0.7.4, such as saved Cloud logins, background responses, batch input references and password attempt limits.
- d7339db: Clarify a few Korean sentences in the Delino Gateway guides and use one term for a route.
- d73d7e0: Update the OwnSand guides for the Linux sandbox `HOME` default, IPv4 forwarding and policy routes on Linux devices, the automatic **No network** selection for Windows sources, the 24-hour storage minimum for exported snapshots and the suspension after a repeated billing unlink, and improve some Korean wording.
- f32c032: Update the SandRun and SandFlow guides: billing requirements for GitHub Actions jobs and workflow runs, the one-sync limit of the MCP server, the calling service in audit events, and where a TypeScript workflow image needs SJE.
- f32c032: Use the console's term for the warm count in the Korean SandRun profile guide and fix awkward Korean wording in the queue guide.
- Updated dependencies [2453a60]
- Updated dependencies [2bdca0e]
- Updated dependencies [fb6229a]
  - delino-ui@0.0.8

## 0.5.9

### Patch Changes

- f38b8f8: Update the BYOA guides for `byoa` 0.2.5.
- bb8b460: Update the Accounts and billing guides: the debt limit for deleting a billing account, a top-up retry that is refused, and where the language and sign-out controls are on a narrow screen.
- bb8b460: Describe in the BYOA guides how releases after `byoa` 0.2.5 handle `OPENCODE_PERMISSION` for OpenCode 1, the error for an invalid value, the exit code for an unknown agent name and the agent versions in the log.
- bb8b460: Describe installing Delino Console on the home screen and where you land after sign-in, keep the product name Delino Console in every language, and reword internal terms.
- 71ee2d6: Update the DeliDev guides for browser sign-in, the Inbox, local agents, Compute, Environments, Workflows, Workspace Admin and Account & Billing.
- 28b2fb5: Use the French word for vendor in the BYOA distribution guide and match the linked heading.
- 28b2fb5: Use one French term for the enrollment token on the OwnSand security page.
- 28b2fb5: Use the French word for runner on the SandRun organization page.
- d3e4947: Correct Gateway troubleshooting for inference requests without a model or a default alias.
- 28b2fb5: Name the account tier in the Japanese Gateway guide as the console does.
- 28b2fb5: Write the Japanese BYOA release and Gateway production checklists in the polite form.
- 71ee2d6: Update the Lino guides for browser sign-in and the Linux app, and quote the labels that the app shows in each language.
- 8f6a407: Correct the credential statement of the billing status command on the non-payment guide page in every locale.
- 1ecb0bd: Say in the OwnSand guides that `sandbox exec` and the Go SDK wait for a paused sandbox to resume, instead of saying that commands fail.
- 1ecb0bd: Quote the OwnSand and SandRun console labels in the translated guides exactly as the console shows them.
- 1ecb0bd: Use one term for each concept in the Korean, Japanese and Chinese OwnSand and SandRun guides.
- 28b2fb5: Name the OwnSand device pool consistently in the Portuguese SandRun guide.
- 28b2fb5: Say in the Portuguese guide that Apple notarized the macOS files, not that it authenticated them.
- 28b2fb5: Use the Portuguese word for runner on the SandRun organization page.
- 3463a8d: Correct the SandCrew and SandFlow guides: quote the labels that the localized consoles show, say that an empty memory document cannot be saved, and use consistent wording in the translations.
- fec3d6b: Show the required flags in the image update command of the SandRun image guide in every locale.
- 2aa30f2: Quote the base image source option of the SandRun runner-images guide as the Simplified Chinese console shows it.
- 8cd935f: Document the SandRun CLI settings file path on Linux, macOS, and Windows, including when `DELINO_CONFIG_DIR` is set.
- d546b01: State that Gateway Cloud hosted inference needs a billing account in the getting started guide.
- 301420b: Update the Delino Gateway guides for the recovery of unhealthy models: since version 0.7.2, the Gateway tries such a model again after a cooldown, also without health probes. The guides also list the related `rate_limit` answer, and that a failed connection to a provider returns `upstream_failure`.
- 301420b: Add missing details to the Delino Gateway guides: the `PUBLIC_ORIGIN` setting for video links, how `--key-limit`, `--key-expiration` and an interrupted `--batch` account connection behave, and the 128-byte limit for Hybrid installation names.
- b7d2a99: Restore large workspace archives. `backup.restore` now accepts a request of up to 64 MiB, `backup.create` refuses an archive that a restore cannot accept, and size refusals name the limit.
- f2da867: State the length of a new Gateway password as 12 to 1024 bytes on the access and quickstart guide pages.
- b33cfa6: Document the managed video link fields and accepted gateway origins for `PUBLIC_ORIGIN` in every language.
- 3ffbb6a: Document Node.js 24.8.0 or later as the requirement for building Delino Gateway from source.
- 90c5795: Explain how route settings and the operation's output limit determine Gateway usage estimates in all guide languages.
- 850f54e: Explain when Lino is receiving too many requests and how to retry while keeping pending drafts.
- 0c053ae: Say in the OwnSand CLI guide that `sandbox exec --output json` writes one JSON object per line, not a single object.
- 683ac1b: Charge the first 24 hours of snapshot storage when an export completes, including exports deleted between storage samples.
- 921956e: OwnSand suspends an organization immediately when it removes another billing link less than 30 days after the last removal. The first unlink still gives a paying organization 72 hours to link a paying account, and an ownership transfer follows the same rule.
- 0c053ae: Add the **Restore failed** (`restore-failed`) end reason to the OwnSand sandbox guide.
- eafab5e: State pnpm 10.34.10 in the Gateway installation guide.
- b295884: Quote the message that the invite dialog shows after an unconfirmed send in the Delino Accounts billing troubleshooting guide, in all eight languages.
- 2639702: Follow the link of a home page feature card when the click is at the center of the hovered card.
- 5ddec56: Guide SandCrew users to add a personal Codex sign-in file and let organization managers delete legacy files or replace them with an API key.
- 1e952f4: Remove guest Git configuration and hooks from SandRun downloads while preserving commit history and working files.
- 081e248: Accept either `sha256sum` or `shasum` in the SandRun runner image test example.
- 1c03ac0: Match the Japanese SandRun API key replacement guide to the console's revoke button label.
- 0c053ae: Correct the SandRun CLI guide: in JSON output, `session exec` and `session attach` exit with `255` after a `stream_error` or lost output.
- f2a0dad: Clarify the canceled and expired request states in the Spanish, French, Brazilian Portuguese, and Simplified Chinese SandRun GitHub Actions guides.
- 0c053ae: Say in the SandRun profiles guide which OwnSand rejections stop warm runner starts and that other start failures are retried.
- f28e799: Explain how to link a billing account and estimate CI, workflow, archived history and hosted model request charges.
- 87e9eb7: State in the Delino credit guide that the low-balance email is sent only while automatic top-up is off, in all eight languages.
- Updated dependencies [97e732f]
- Updated dependencies [74a9514]
- Updated dependencies [ae92256]
- Updated dependencies [273cbba]
- Updated dependencies [84d497c]
- Updated dependencies [4d81a5c]
- Updated dependencies [ce14318]
  - delino-ui@0.0.7

## 0.5.8

### Patch Changes

- 5ce70c9: Write the home page Features heading of the Markdown and LLM outputs in the page language.
- Updated dependencies [b5c8378]
- Updated dependencies [81fd9c9]
- Updated dependencies [6d1e2a8]
  - delino-ui@0.0.6

## 0.5.7

### Patch Changes

- 81d6742: Correct outdated and inaccurate statements in the BYOA guides and improve some Korean wording.
- a2ee2fa: Add guides for SandCrew, SandFlow, DeliDev and Lino. Explain how to choose an organization in Delino Console, use the Delino CLI and manage sandbox access and capacity.
- 1bfb73b: Correct outdated statements in the Delino Gateway guides, such as the console policy form, the versions that `account`, `mcp` and Gateway Cloud need and the Cloud organization variable, and improve unclear wording.
- 8126665: Update the OwnSand guides for personal API keys, product access roles and SandRun sandboxes, and fix unclear steps and wording.
- 28b4986: Document account management in Delino Accounts, correct the billing email and Gateway Cloud guidance, and improve the Korean and account guide wording.
- 7a22a12: Correct the SandRun guides for shared organizations: where to copy the organization ID, who can reach runner sandboxes, the Console pages that replace CLI commands, and Windows support.

## 0.5.6

### Patch Changes

- 2dfa037: Update all eight languages for Delino Console, shared organizations, product permissions and device setup.
- e7f8c84: List dev session pause and resume among the SandRun audit events, and use the console's word for removing a member in the Korean guide.
- 2e2f9c4: Update the OwnSand guides for the Firecracker jail, the signed Linux image, placement by host load and the status output, in all languages.

## 0.5.5

### Patch Changes

- db31653: Bind provider secret references to an approved provider origin. **Breaking:** add `Origin`, the origin of the provider's base URL, to every `SECRET_STORES` entry with the purpose `provider`. Until you add it, the gateway does not read that secret.
- 1846603: Update the BYOA guides for `byoa` 0.2.3.
- b08e728: Document the BYOA React controls for runs that an application manages, and correct three Korean sentences in the BYOA guides.
- db3ea64: Show readable values in `ownsand-agent status` instead of protobuf enum names (`up to date`, `linux`), and reword some agent and guest error messages.
- f208a36: Quote the current console labels in the OwnSand, SandRun and billing guides.
- 1673ff8: Limit the stored management audit log: keep only the newest refused and anonymous management calls, and keep the total of refused calls for each action and outcome. Authenticated management actions stay until `AUDIT_TTL`, as before. The installation-wide `audit.list` returns the totals.
- 6a214e3: Say in the Gateway Cloud guide which features the Cloud console has no page for.
- 6a214e3: Fix two Korean sentences in the Gateway guides: the term for revoking an installation and the provider's native request format.
- 6a214e3: Document that a `mask` rule blocks a tool call whose JSON arguments have duplicate keys or are nested too deeply.
- bd40cc6: Update the Gateway guides for batch input files, streams without token counts, and provider containers and conversations.
- 173cbb6: Update the Gateway guides for audio output under content rules, held webhook events, public status labels, installation names and organization owners.
- bd4edd2: Use one term for each concept in the Spanish and Brazilian Portuguese translations.
- bd4edd2: Use the glossary terms in the French and German translations.
- bd4edd2: Use one term for each concept in the Korean and Japanese translations, as the shared glossary defines, and ask Korean confirmation questions in the formal register.
- bd4edd2: Use one Simplified Chinese term for each concept, as the translation glossary defines it.
- 21afe4c: Reword the top-up dispute, macOS guest limit and request requeue messages, and the guides that quote them.
- 7be264a: Correct the OwnSand guides: Delino provides a signed Linux base image that `ownsand-agent image install` downloads, and the agent reference lists `image install` and `impact`.
- 6630a01: Fixed awkward wording and inconsistent terms in the Delino Gateway guides.
- 21afe4c: Fix awkward and unclear wording in the BYOA, OwnSand and SandRun guides and their translations.
- 42d517e: Polish the wording of the Gateway consoles. Korean text now uses the formal `합니다` style, Korean and Japanese name an installation consistently with the guides, and several labels in English, Japanese, Chinese, Spanish and Portuguese read more naturally.
- 11d600a: The troubleshooting guides quote the corrected server error messages.
- cd115b0: Price Anthropic cache writes by their lifetime. Without `CacheWriteUSD`, a 5-minute write now costs 1.25 times the input price instead of the input price. A 1-hour write now costs 2 times the input price, or `CacheWriteUSD` if that is higher. Before, `CacheWriteUSD` priced 1-hour writes. Records that were settled before the upgrade keep their amounts.
- 1d1efed: Require GitHub admin access to the organization to connect a SandRun GitHub App installation. A user who can only see the installation can no longer link it.
- 68be05d: Show prepaid balances, usage and alerts in credits. One USD buys 1,000 credits before tax. Enter top-ups and thresholds in multiples of 10 credits. Payments and invoices stay in USD.
- Updated dependencies [2fca572]
  - delino-ui@0.0.5

## 0.5.4

### Patch Changes

- f76a9b0: Reword the messages for a failed turn and a failed logout. `codex failed the turn` and `claude failed the turn` are now `codex could not complete the turn` and `claude could not complete the turn`.
- 5e393af: Use the Delino logo for the favicon, Apple touch icon, navigation bar and home page on delino.io and docs.delino.io.
- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- daee061: The device guides quote the corrected image build message.
- 75b795d: Correct awkward and wrong phrases in newly translated guide and home page text.
- f76a9b0: Reword the message of a `delino sandrun sync` that finds the sync lock. It now starts with `another sync is running in this dev session`.
- Updated dependencies [81eca3a]
  - delino-ui@0.0.4

## 0.5.3

### Patch Changes

- 20dcd52: Name pnpm 10.34.5 in the Gateway source build requirements.

## 0.5.2

### Patch Changes

- 8a3f856: Update the BYOA guides for `byoa@0.2.0`: the release downloads, the Tauri versions, the Go import path and the npm package version.
- 71682ca: Describe the `delino` command in the OwnSand and SandRun guides and on the download page.
- 7cc015b: Address readers formally in the Spanish and Simplified Chinese SandRun guides.
- a78cf43: Update the Gateway source link in the guides after the move to `oss-servers/`.
- d9b4844: Describe pausing and resuming a dev session and runner profiles without a maximum TTL in the SandRun guides, and update the CLI reference to version 0.1.
- 633a42e: Update the SandRun guides for GitHub Actions runners and dev sessions. Remove instructions for retired vendor integrations.

## 0.5.1

### Patch Changes

- a7e971e: Show the new source path of the `delino-gateway` command in the installation guide.
- 1592ec8: Show the new package name of the Gateway web console in the installation guide.
- 07cd1e4: Address readers formally ("您") in the Simplified Chinese guides.
- 4fce734: Address readers formally ("usted") in the Spanish guides.
- 749fedd: Describe Polar as the payment provider in the billing guides, and add the payment confirmation of a top-up, the effect of an open chargeback and how to change the payment method.
- b28250f: Make the BYOA guides easier to read in every language, and show the English button and message names exactly as they appear in the application.
- e1d82b9: Rewrite stiff sentences in the introduction, getting started and billing guides, and use the exact console labels in every translation.
- f015634: The Delino Gateway guides read more naturally in every language, and the button and tab names match the translated console.
- 3749fba: Make the OwnSand guides easier to read in every language and match the names of buttons and states to the OwnSand console.
- 5ac20e2: Make the SandRun guides easier to read in every language, and use the exact names of the SandRun console in the translated guides.
- ef0cd1d: Move focus to the visible Search button when you dismiss Search that the shortcut opened from a page without a focused control. Focus no longer stays on the page body.

## 0.5.0

### Minor Changes

- d29027d: Document how to pool your own AI subscriptions and how to operate Delino Gateway with an AI agent. The Gateway guides also describe the setup of Claude Code, Codex and OpenCode, the model catalog with price reviews, the errors that name the incorrect field, and what these functions do in Gateway Cloud.

## 0.4.0

### Minor Changes

- a7d3ddd: Document BYOA. New pages describe the quickstart, the Tauri integration, the React components and hooks, runs and permissions, the distribution of an application, the `byoa` command, the supported agents, the protocol, the Go packages, security and troubleshooting.
- ec94d1e: Document Delino Gateway completely. New pages describe the installation, Docker Compose, the quickstart, providers and keys, routing, virtual keys, policies and budgets, applications, the inference API, usage, monitoring, agent runs, access, configuration, deployment, backup and upgrade, Gateway Cloud, the CLI, settings, security and troubleshooting.
- f1df1b2: Document SandRun completely. New pages describe the quickstart, the OwnSand link, runner images and profiles, GitHub Actions, sessions of Claude Code, Cursor and Devin, dev sessions, the MCP server, the queue, organizations, the CLI, the Go SDK, security and troubleshooting.

### Patch Changes

- 3f02d55: Keep Search open when Enter confirms an input method composition. Safari reports that Enter as key code 229 with `isComposing` false, and Search no longer opens the selected result for it.

## 0.3.0

### Minor Changes

- 8668caf: Document OwnSand completely. New pages describe the quickstart, Linux, macOS and Windows devices, base images, larger Linux images, device management, sandboxes, commands and files, snapshots and templates, networking, organizations, the CLI, the agent command, the Go SDK, security and troubleshooting.
- c2be19e: Group the guide pages of Delino Docs into sections, and expand the shared guides. The sidebar shows the pages of the open section. New pages describe the downloads, the Delino account, billing accounts and their members, credit, prices, non-payment and billing problems.

### Patch Changes

- 098bcfd: Keep the Guide drawer open when an Escape that belongs to an IME composition reaches it from the Docs search dialog. An ordinary Escape still closes search first and the drawer second.

## 0.2.0

### Minor Changes

- a1e6201: Replace the placeholder pages with an introduction and a getting started guide, and add guides for Delino Gateway, OwnSand, SandRun, and accounts and billing in every language.

## 0.1.2

### Patch Changes

- b5d82cd: Expose documentation search results to assistive technology as the listbox that the search box announces. Each result is an option, and the current result is marked as selected. Tab now skips the results. Use ArrowUp, ArrowDown and Enter to open one, or use a pointer.
- c1abb1f: Keep the appearance button usable when the browser cannot save the preference: it still switches both ways and reports the appearance of the page.
- 4239970: Keep the URL fragment, together with the query, when switching the documentation or site language.
- de032a4: Keep the selected language in the links of home feature cards. A feature card that links to the sibling site now opens the same-language home page in the browser and in the page Markdown and `llms-full.txt`. Explicit language URLs, relative URLs, other origins and unlinked cards are unchanged.
- 0ddb76f: Keep keyboard activation of the medium navigation button working after a canceled touch.
- dfdf8c0: Keep the medium navigation popup open when a link opens another tab or window.
- a7910f6: Keep link navigation, such as a language switch, working when the query has a literal `%`.
- 365a34f: Return keyboard focus to the small navigation button when a link to the current page closes the menu.
- 79fa30a: Publish the description of each language in the HTML and Open Graph metadata of its home and 404 pages. Translated pages previously carried the English site description.

## 0.1.1

### Patch Changes

- 7e125d5: Collapse an expanded Languages disclosure on the first Escape in the small and medium navigation, also when focus is on another control of the panel, and close the navigation on the second Escape.
- 6185db5: Release the Guide body scroll lock when an open mobile drawer widens to the desktop layout, and never lock the body when Menu is activated between 768 and 1280 px.
- f06cdf0: Keep the Docs search dialog open when Escape belongs to an IME composition. An ordinary Escape still dismisses search and restores focus.
- bdd648b: Write the Markdown discovery line of translated pages in the page language, and build one 404 page per language so a missing `/<lang>/...` URL shows its own language without a hydration mismatch.
- 17a01e6: Show the Guide drawer backdrop at exactly 768 CSS pixels, so it matches the width where the drawer opens and locks body scroll.
- aad6c02: Update `@rspress/core` to 2.1.6 and port the version-pinned Rspress patch to it.

## 0.1.0

### Minor Changes

- 7e05aea: Show the apps in Korean, Japanese, Simplified Chinese, Spanish, French, German and Brazilian Portuguese in addition to English. Delino Site and Delino Docs serve each language under `/<lang>/` and keep English at the existing routes. Delino Accounts, the OwnSand console and the SandRun console select the stored language or the best match for the browser languages, and show a language menu on every page.

### Patch Changes

- ca77d18: Keep compact navigation and its language and appearance controls reachable at fractional viewport widths.
- 6adce8d: Close the hover-opened desktop language menu on the first Enter or Space press.
- 7a90c40: The medium navigation in the docs header now closes when the viewport leaves its 769 to 1280 pixel range, so returning to the range shows it closed. Escape also closes a hover-opened medium navigation while focus stays on a page link, and leaves focus on that link.
- c48150b: Close the medium navigation popup with a second touch tap on its button.
- 9897780: Close the small navigation screen only when the viewport is wider than 768 CSS pixels.
- ad16728: Close the small navigation screen and release its body scroll lock when a link to the current page is activated.
- fca7765: Make the compact language selector operable with the keyboard. Escape closes the language selector first and returns focus to its button.
- 004fc82: Remove the broken Markdown alternate and discovery hint from the Delino Docs 404 page.
- 43523b1: Make the desktop appearance switch accessible by keyboard. The switch has a localized name and reports whether dark mode is active.
- 192e86a: Keep keyboard focus inside Docs search, restore it after dismissal, and make Clear and Cancel keyboard accessible. Enter opens only a result for the current query.
- 02c2ea8: Make the desktop language selector accessible with a keyboard.
- 937937e: The Japanese getting started page now has the heading 使い始める, so it no longer repeats the heading of the introduction page.
- 0e79294: Keep the Guide drawer open with its scroll lock when the compact header screen closes above it, and move focus to the Menu button when Escape closes the drawer from a drawer link.
- 6d136f2: Make the mobile search icon a localized button that users can reach and activate with the keyboard.
- 53374ac: Return focus to the visible Search button when search closes and its opener is hidden or removed.
- 10bdf2d: Improve the contrast of unselected search result titles in light mode on Delino Docs. Keep the two Rspress theme stylesheets identical.
- 10aaa2c: Expose the active search result to assistive technology in the Docs search dialog. The search box is now a combobox whose `aria-activedescendant` points at the result that Enter opens, and it clears when the results are not valid.
- a465384: Make the brand contrast e2e checks fail when a checked Rspress custom property is undefined, and pin the dark `--rp-c-brand-light` and `--rp-c-brand-lighter` values. An undefined variable no longer passes the contrast check through the inherited text color.
- 86ce50d: Close the mobile Guide drawer with Escape and skip its links when the drawer is closed.
- 2a6bfc4: Hide the agent-only Markdown discovery hint from assistive technology and keep it available in the HTML for automated readers.
- 9cd716a: Keep the home hero action label and gradient fully opaque on hover in both color modes. Use the shadow for hover feedback.
- 9bf0321: Keep the raw query string, including encoded `?`, `#` and `%` and URL values, when a visitor switches language from the small, medium or desktop menu.
- b1fd9ac: Keep the page language in the sibling-site links of the generated Markdown home pages and `llms-full.txt`.
- 05eb544: Use the visible localized text as the accessible name of the 404 home link.
- 94bcdbd: Use the current language for the documentation search textbox's accessible name.
- 0c2aa21: Localize the description at the top of each language's `llms.txt` discovery index.
- 9f02e45: Localize the accessible name of the responsive header navigation buttons.
- 84f7051: Keep the primary action label readable when hovering over the light home hero button.
- 205be34: Publish absolute hreflang alternates, Markdown discovery links and `llms.txt` links on the production origin, so they match the sitemap locations.
- 1f2c722: Improve the contrast of the desktop search shortcut label in both color modes.
- 7f3a43d: Show a keyboard focus outline on the compact navigation buttons in Delino Docs.
- 86e58ba: Fix low-contrast Rspress theme colors: the hovered 404 home link in dark mode, the hovered overview group title in light mode, the white hero button label along the gradient and the hero wordmark gradient in dark and light mode. The site feature cards also get distinct placeholder titles, so Rspress no longer reports duplicate keys.
- 8592ca9: Bound the medium navigation popup to the viewport under the sticky header and scroll its content, so every language choice stays reachable in short viewports.
- 5c1d849: Remove the mobile navigation resize listener when the menu closes or unmounts.
