# @apps/delino-docs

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
