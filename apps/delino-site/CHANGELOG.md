# @apps/delino-site

## 0.2.17

### Patch Changes

- Updated dependencies [e61e86e]
- Updated dependencies [cdc13e8]
- Updated dependencies [7e24c2d]
- Updated dependencies [26f0930]
- Updated dependencies [86e8c4c]
- Updated dependencies [98dae2e]
- Updated dependencies [94e8349]
- Updated dependencies [8771090]
  - delino-ui@0.0.14

## 0.2.16

### Patch Changes

- 2158418: Update outdated SandRun, SandCrew, SandFlow, and Delino CLI marketing copy, align model provider wording, and polish Korean translations on `delino.io`.
- Updated dependencies [f3484e4]
- Updated dependencies [c304386]
- Updated dependencies [b252e72]
- Updated dependencies [fce5045]
- Updated dependencies [424bbed]
- Updated dependencies [2ce3358]
- Updated dependencies [b442c5e]
  - delino-ui@0.0.13

## 0.2.15

### Patch Changes

- Updated dependencies [f2f39fe]
  - delino-ui@0.0.12

## 0.2.14

### Patch Changes

- 656e24e: Update the privacy page to say that Delino Docs has guides for Lino and the developer tools, remove the outdated SandRun linking step from the Lino page, and correct a Korean particle on the privacy page.
- Updated dependencies [4579124]
- Updated dependencies [eaee1cd]
- Updated dependencies [01a3031]
- Updated dependencies [621c3b3]
  - delino-ui@0.0.11

## 0.2.13

### Patch Changes

- Updated dependencies [8142a9b]
  - delino-ui@0.0.10

## 0.2.12

### Patch Changes

- Updated dependencies [fbc6d36]
  - delino-ui@0.0.9

## 0.2.11

### Patch Changes

- 8d95e90: Publish the existing Delino logo at the legacy paths used by the Logto sign-in experience.
- 31ea646: Open subscription checkout with Paddle.js on Delino Accounts and allow Paddle invoice PDFs in DeliDev. Set the public DELINO_ACCOUNTS_PADDLE_CLIENT_TOKEN repository variable before deployment and use the same Paddle environment as Accounts API.
- 7c8ba15: Reword unclear text in Lino, DeliDev and the marketing site, and call an organization an organization in Lino.
- 7c8ba15: Say that DeliDev mobile builds are in internal testing, and describe sharing to Lino from the iPhone app.
- Updated dependencies [2453a60]
- Updated dependencies [2bdca0e]
- Updated dependencies [fb6229a]
  - delino-ui@0.0.8

## 0.2.10

### Patch Changes

- 71ee2d6: Say that Lino tasks run on a device of the organization, that the Lino apps have no public download yet and that the Linux app has no computer setup.
- a931691: State on the privacy page that Delino hosts Lino data and that your selected model vendor processes Lino turns.
- bb8b460: Say on the home page that Delino stores what you save in Lino, reword internal terms on the privacy page, and keep the product name Delino Console in Chinese.
- 2639702: Follow the link of a home page feature card when the click is at the center of the hovered card.
- Updated dependencies [97e732f]
- Updated dependencies [74a9514]
- Updated dependencies [ae92256]
- Updated dependencies [273cbba]
- Updated dependencies [84d497c]
- Updated dependencies [4d81a5c]
- Updated dependencies [ce14318]
  - delino-ui@0.0.7

## 0.2.9

### Patch Changes

- Updated dependencies [b5c8378]
- Updated dependencies [81fd9c9]
- Updated dependencies [6d1e2a8]
  - delino-ui@0.0.6

## 0.2.8

### Patch Changes

- 991cfb6: Add SandCrew, SandFlow, DeliDev, and the Delino CLI to the product overview. Explain Lino mobile sharing and where each service stores data.
- 28b4986: State that Delino stores the material saved in Lino, and fix awkward wording on the marketing site.

## 0.2.7

### Patch Changes

- 7bf8a78: Correct the Go SDK, mobile sharing, task requirements and documentation
  claims on delino.io, and reword the marketing text in all languages.

## 0.2.6

### Patch Changes

- 7d12912: Redesign delino.io to highlight Lino alongside developer infrastructure and add dedicated Lino, Developers, Privacy, and About pages across all registered languages.
- bd4edd2: Use one term for each concept in the Spanish and Brazilian Portuguese translations.
- bd4edd2: Use the glossary terms in the French and German translations.
- bd4edd2: Use one term for each concept in the Korean and Japanese translations, as the shared glossary defines, and ask Korean confirmation questions in the formal register.
- bd4edd2: Use one Simplified Chinese term for each concept, as the translation glossary defines it.
- 6630a01: The German site now addresses readers formally, and the Simplified Chinese home page uses the same term for coding agents as the documentation.
- Updated dependencies [2fca572]
  - delino-ui@0.0.5

## 0.2.5

### Patch Changes

- 5e393af: Use the Delino logo for the favicon, Apple touch icon, navigation bar and home page on delino.io and docs.delino.io.
- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.
- 75b795d: Correct awkward and wrong phrases in newly translated guide and home page text.
- Updated dependencies [81eca3a]
  - delino-ui@0.0.4

## 0.2.4

### Patch Changes

- 570a6bb: Address users formally ("usted") in the Spanish consoles, app and website.
- 633a42e: Update the SandRun guides for GitHub Actions runners and dev sessions. Remove instructions for retired vendor integrations.

## 0.2.3

### Patch Changes

- a230027: Rewrite stiff sentences on the home page in every language so that they read naturally.
- ef0cd1d: Move focus to the visible Search button when you dismiss Search that the shortcut opened from a page without a focused control. Focus no longer stays on the page body.

## 0.2.2

### Patch Changes

- 3f02d55: Keep Search open when Enter confirms an input method composition. Safari reports that Enter as key code 229 with `isComposing` false, and Search no longer opens the selected result for it.

## 0.2.1

### Patch Changes

- 098bcfd: Keep the Guide drawer open when an Escape that belongs to an IME composition reaches it from the Docs search dialog. An ordinary Escape still closes search first and the drawer second.

## 0.2.0

### Minor Changes

- 7421678: Replace the placeholder home page with a headline and product cards for Delino Gateway, OwnSand and SandRun in every language. Each card links to the guide of its product.

## 0.1.2

### Patch Changes

- f9ce836: Expose the hero headline of every home page as its level 1 heading and put the hero and the feature cards in one `main` landmark. The page looks the same.
- 4239970: Keep the URL fragment, together with the query, when switching the documentation or site language.
- de032a4: Keep the selected language in the links of home feature cards. A feature card that links to the sibling site now opens the same-language home page in the browser and in the page Markdown and `llms-full.txt`. Explicit language URLs, relative URLs, other origins and unlinked cards are unchanged.
- dfdf8c0: Keep the medium navigation popup open when a link opens another tab or window.
- a7910f6: Keep link navigation, such as a language switch, working when the query has a literal `%`.
- 365a34f: Keep keyboard activation of the medium navigation button working after a canceled touch.
- dfdf8c0: Restore keyboard focus to the navigation trigger after Enter selects a language in the medium popup.
- f9ce836: Keep keyboard focus on the navigation button after Enter selects a language in the small navigation menu.
- c1abb1f: Keep the Dark mode button in agreement with the page after the appearance changes in another tab or with the system preference.

## 0.1.1

### Patch Changes

- 7450df7: Close the medium navigation popup with a second touch tap on its button.
- 7e125d5: Collapse an expanded Languages disclosure on the first Escape in the small and medium navigation, also when focus is on another control of the panel, and close the navigation on the second Escape.
- d44fd86: Keep the appearance toggle in sync with the document theme when the browser rejects the storage write.
- f06cdf0: Keep the Docs search dialog open when Escape belongs to an IME composition. An ordinary Escape still dismisses search and restores focus.
- bdd648b: Write the Markdown discovery line of translated pages in the page language, and build one 404 page per language so a missing `/<lang>/...` URL shows its own language without a hydration mismatch.
- aad6c02: Update `@rspress/core` to 2.1.6 and port the version-pinned Rspress patch to it.

## 0.1.0

### Minor Changes

- 7e05aea: Show the apps in Korean, Japanese, Simplified Chinese, Spanish, French, German and Brazilian Portuguese in addition to English. Delino Site and Delino Docs serve each language under `/<lang>/` and keep English at the existing routes. Delino Accounts, the OwnSand console and the SandRun console select the stored language or the best match for the browser languages, and show a language menu on every page.

### Patch Changes

- ca77d18: Keep compact navigation and its language and appearance controls reachable at fractional viewport widths.
- 6adce8d: Close the hover-opened desktop language menu on the first Enter or Space press.
- 47a89d8: Escape now closes a hover-opened medium navigation in the site header while focus stays on a page link, and leaves focus on that link.
- 9897780: Close the small navigation screen only when the viewport is wider than 768 CSS pixels.
- fca7765: Make the compact language selector operable with the keyboard. Escape closes the language selector first and returns focus to its button.
- 506b4e0: Remove the Markdown alternate and hint from the Delino Site 404 page.
- 9d42b94: Make the Dark mode toggle reachable and operable by keyboard in the desktop navbar and both compact menus.
- 02c2ea8: Make the desktop language selector accessible with a keyboard.
- 0e79294: Keep the Guide drawer open with its scroll lock when the compact header screen closes above it, and move focus to the Menu button when Escape closes the drawer from a drawer link.
- 53374ac: Return focus to the visible Search button when search closes and its opener is hidden or removed.
- 10bdf2d: Improve the contrast of unselected search result titles in light mode on Delino Docs. Keep the two Rspress theme stylesheets identical.
- 10aaa2c: Expose the active search result to assistive technology in the Docs search dialog. The search box is now a combobox whose `aria-activedescendant` points at the result that Enter opens, and it clears when the results are not valid.
- a465384: Make the brand contrast e2e checks fail when a checked Rspress custom property is undefined, and pin the dark `--rp-c-brand-light` and `--rp-c-brand-lighter` values. An undefined variable no longer passes the contrast check through the inherited text color.
- 2a6bfc4: Hide the agent-only Markdown discovery hint from assistive technology and keep it available in the HTML for automated readers.
- 9cd716a: Keep the home hero action label and gradient fully opaque on hover in both color modes. Use the shadow for hover feedback.
- 9bf0321: Keep the raw query string, including encoded `?`, `#` and `%` and URL values, when a visitor switches language from the small, medium or desktop menu.
- b1fd9ac: Keep the page language in the sibling-site links of the generated Markdown home pages and `llms-full.txt`.
- 87db9a4: List the home page of each language in `llms.txt`, so the index links to the Markdown file that `llms-full.txt` contains.
- 05eb544: Use the visible localized text as the accessible name of the 404 home link.
- 87db9a4: Label the feature cards in the home page Markdown and `llms-full.txt` with a translated heading instead of the English `Features`.
- 9f02e45: Localize the accessible name of the responsive header navigation buttons.
- 84f7051: Keep the primary action label readable when hovering over the light home hero button.
- 205be34: Publish absolute hreflang alternates, Markdown discovery links and `llms.txt` links on the production origin, so they match the sitemap locations.
- d317498: Close the medium navigation popup when the viewport leaves the medium range, so that it returns collapsed.
- 86e58ba: Fix low-contrast Rspress theme colors: the hovered 404 home link in dark mode, the hovered overview group title in light mode, the white hero button label along the gradient and the hero wordmark gradient in dark and light mode. The site feature cards also get distinct placeholder titles, so Rspress no longer reports duplicate keys.
- 8592ca9: Bound the medium navigation popup to the viewport under the sticky header and scroll its content, so every language choice stays reachable in short viewports.
- 126a100: Show a visible keyboard focus outline on both compact navigation buttons in light and dark mode.
- 5c1d849: Remove the mobile navigation resize listener when the menu closes or unmounts.
