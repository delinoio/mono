# @servers/lino-api

## 0.0.6

### Patch Changes

- 850f54e: Explain when Lino is receiving too many requests and how to retry while keeping pending drafts.
- 369c1ae: Limit how quickly each signed-in user can make Lino requests and how many large uploads and downloads can run at once. The API returns a typed rate-limit error when a request exceeds a limit.
- 917c9ee: Keep a saved link searchable by its decoded title when another part of the link has a malformed or non-UTF-8 percent escape.

## 0.0.5

### Patch Changes

- f987dc9: Keep error-level log calls from panicking when `SENTRY_DSN` is set and the first error attribute is a value whose `Error` method panics, such as a nil pointer. The error report now uses the same text as standard output.

## 0.0.4

### Patch Changes

- ddba003: Correct the computer setup and attachment text, point a too-long message to "Save only", and reword the phone share instructions.

## 0.0.3

### Patch Changes

- 7bf8a78: Name the app "Lino" in the sign-in message that the mobile builds also show,
  quote the chat-only mode by its button label in the Spanish, French, German
  and Portuguese notices, and use the app's Korean word for a memory on the
  phone share page.

## 0.0.2

### Patch Changes

- bd4edd2: Use one term for each concept in the Korean and Japanese translations, as the shared glossary defines, and ask Korean confirmation questions in the formal register.
- a22e164: Redesign the Lino mobile Web Share Target page (`/share/`) to match the Delino UI light and dark visual tokens with card-based draft review and safe-area sticky actions.
- a53e54f: Reword two assistant messages and the Korean and Japanese share page text.
- 1add82a: Replace all service logos with a unified Delino folded-ribbon vector logo system grounded in the finalized Delino brand mark across web favicons, desktop and mobile Tauri icons, Lino share PWA icons, Gateway console, and shared `delino-ui` brand and app-switcher components.
- a2d6618: Update `github.com/jackc/pgx/v5` to 5.14.0 (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5).
- 0d95751: Update the container base image from Debian 12 to Debian 13.

## 0.0.1

### Patch Changes

- d230657: Store personal memory, run delegated follow-ups, prepare briefings and accept mobile shares for Lino. Recheck retrieved sources before starting a model session. Keep a slot for conversation while specialists work.
