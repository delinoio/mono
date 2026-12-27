// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import * as path from "node:path";
import { defineConfig, type LlmsTxtRenderer } from "@rspress/core";
import sections from "./guide-sections.json" with { type: "json" };
import { guideSidebars } from "./guide-sidebar";
import registry from "./i18n/locales.json" with { type: "json" };
import { localizeCrossSiteHref } from "./theme/cross-site-link";

// `pnpm dev` runs this server through portless (`dev` script), which assigns
// a free loopback port in `PORT` and sets `PORTLESS_URL`. Read `PORT` only in
// that case, so a `PORT` exported by the shell does not move the fixed port of
// `dev:app`. `rspress preview` reads `PORT` and `HOST` itself, before this
// configuration, so the `preview` script runs through
// `scripts/dev/rspress-preview.mjs`, which removes both variables.
const devPort =
  process.env.PORTLESS_URL && process.env.PORT
    ? Number(process.env.PORT)
    : 13500;

type Messages = Record<string, string>;

// Reads `i18n/messages/<lang>.json`, or returns `undefined` when the catalog
// does not exist yet.
const readCatalog = (lang: string): Messages | undefined => {
  try {
    return JSON.parse(
      readFileSync(path.join(__dirname, "i18n", "messages", `${lang}.json`), {
        encoding: "utf8",
      }),
    ) as Messages;
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") {
      return undefined;
    }
    throw error;
  }
};

const source = readCatalog(registry.sourceLang);
if (source === undefined) {
  throw new Error(
    `Missing source catalog i18n/messages/${registry.sourceLang}.json`,
  );
}

// `delino-i18n translate` generates the target catalogs. A target text that
// is not generated yet falls back to the English source text, so the site
// still builds before generation. The `test` script (`delino-i18n check`)
// fails on every missing or stale translation, so CI does not accept the
// fallback.
const catalogs = registry.locales.map(({ lang, label }) => ({
  lang,
  label,
  messages: { ...source, ...readCatalog(lang) },
}));

const THEME_PREFIX = "theme.";

// Workaround: Rspress 2.1.6 passes the top-level `description` (the English
// source text) to the `llms.txt` generator of every language, so a localized
// index would open with the English description. This renderer reproduces the
// default Rspress `llms.txt` format (H1 title, `>` description, `##` route
// sections with `- [title](link): description` entries) but takes the
// description from the catalog of the index's language. `llms-full.txt` is
// unaffected. Remove it when Rspress supplies the locale description to the
// generator, which makes the default output localized.
const renderLlmsTxt: LlmsTxtRenderer = ({ title, lang, sections }) => {
  const description = catalogs.find((catalog) => catalog.lang === lang)
    ?.messages.description;
  const summary = title
    ? `# ${title}${description ? `\n\n> ${description}` : ""}`
    : "";
  const lines: string[] = [];
  for (const section of sections) {
    lines.push(`\n## ${section.title}\n`);
    lines.push(
      ...section.pages.map(
        (page) =>
          `- [${page.title}](${page.link})${page.description ? `: ${page.description}` : ""}`,
      ),
    );
  }
  if (summary) {
    return lines.length > 0 ? `${summary}\n${lines.join("\n")}` : summary;
  }
  return lines.join("\n").trimStart();
};

export default defineConfig({
  root: path.join(__dirname, "docs"),
  // Keep build output in the repository-wide ignored `dist` directory.
  outDir: "dist",
  base: "/",
  builderConfig: {
    output: { copy: ["../../assets/delino-logo.png"] },
    server: {
      // Loopback port that `devPort` selects for `rspress dev` and `rspress
      // preview`; fail instead of picking another port on conflict. The
      // Rspress CLI has no strict-port flag, so only this config can express
      // the rule. The e2e suite overrides it with explicit `--host` and
      // `--port` flags.
      host: "127.0.0.1",
      port: devPort,
      strictPort: true,
    },
  },
  // English pages live in `docs/en/` and keep their unprefixed routes; the
  // other registered languages use `docs/<lang>/` and `/<lang>/`.
  lang: registry.sourceLang,
  locales: catalogs.map(({ lang, label, messages }) => ({
    lang,
    label,
    title: "Delino Docs",
    description: messages.description,
  })),
  // Language selection is explicit: never redirect by browser language.
  route: { localeRedirect: "never" },
  // Default theme texts come from the `theme.*` catalog entries, so every
  // registered language gets translated theme UI (Rspress does not ship all
  // of them). A default text without a source catalog entry, or a catalog
  // entry that the pinned Rspress does not define, fails the build, so a
  // Rspress upgrade cannot add untranslated theme text or leave stale keys.
  i18nSource: (defaults) => {
    const names = Object.keys(source)
      .filter((key) => key.startsWith(THEME_PREFIX))
      .map((key) => key.slice(THEME_PREFIX.length));
    for (const name of Object.keys(defaults)) {
      if (!names.includes(name)) {
        throw new Error(
          `Missing theme text ${THEME_PREFIX}${name} in i18n/messages/${registry.sourceLang}.json`,
        );
      }
    }
    for (const name of names) {
      if (!(name in defaults)) {
        throw new Error(
          `Unknown theme text ${THEME_PREFIX}${name} in i18n/messages/${registry.sourceLang}.json`,
        );
      }
      for (const { lang, messages } of catalogs) {
        defaults[name] = {
          ...defaults[name],
          [lang]: messages[`${THEME_PREFIX}${name}`],
        };
      }
    }
    return {
      ...defaults,
      ...Object.fromEntries(
        Object.keys(source)
          .filter((key) => key.startsWith("browser."))
          .map((key) => [
            key,
            Object.fromEntries(
              catalogs.map(({ lang, messages }) => [lang, messages[key]]),
            ),
          ]),
      ),
      navMenuLabel: Object.fromEntries(
        catalogs.map(({ lang, messages }) => [lang, messages["nav.menuLabel"]]),
      ),
      searchClearLabel: Object.fromEntries(
        catalogs.map(({ lang, messages }) => [
          lang,
          messages["search.clearLabel"],
        ]),
      ),
      // Heading above the feature cards of the Markdown home layout.
      featuresHeading: Object.fromEntries(
        catalogs.map(({ lang, messages }) => [
          lang,
          messages["home.featuresHeading"],
        ]),
      ),
      // Markdown discovery line of the `LlmsHint` theme override; the
      // `{{llmsTxtUrl}}` and `{{llmsFullTxtUrl}}` placeholders take the URLs.
      llmsHintText: Object.fromEntries(
        catalogs.map(({ lang, messages }) => [lang, messages["llms.hintText"]]),
      ),
    };
  },
  title: "Delino Docs",
  // No top-level `description`: the Rspress layout resolves the HTML and Open
  // Graph description of a page as `page.description || site.description ||
  // <locale description>`, so a top-level text (the English source text)
  // would win over the per-language `description` of `locales` for every page
  // without its own description, such as the translated homes and 404 pages.
  // Each language therefore gets its description from `locales` above, which
  // takes its catalog text, or the English source text while the catalog does
  // not exist yet. Pages that have their own description keep it.
  llms: { llmsTxt: renderLlmsTxt },
  icon: "../../assets/delino-logo-96.png",
  head: [["link", { rel: "apple-touch-icon", href: "/delino-logo.png" }]],
  logo: "/delino-logo-96.png",
  logoText: "Delino Docs",
  // One absolute origin: Rspress derives hreflang alternates, Markdown
  // discovery links and the sitemap locations from it.
  siteOrigin: "https://docs.delino.io",
  themeConfig: {
    // Navigation and sidebar per language, with texts from that language's
    // catalog and links under its `/<lang>` route prefix. The delino.io link
    // opens Delino Site in the same language.
    locales: catalogs.map(({ lang, label, messages }) => {
      const prefix = lang === registry.sourceLang ? "" : `/${lang}`;
      return {
        lang,
        label,
        title: "Delino Docs",
        description: messages.description,
        nav: [
          {
            text: messages["nav.guide"],
            link: `${prefix}/guide/introduction`,
            activeMatch: `${prefix}/guide/`,
          },
          {
            text: "delino.io",
            link: localizeCrossSiteHref("https://delino.io", lang),
          },
        ],
        sidebar: guideSidebars({
          docsRoot: path.join(__dirname, "docs"),
          lang,
          sourceLang: registry.sourceLang,
          messages,
          sections,
        }),
      };
    }),
    socialLinks: [
      { icon: "github", mode: "link", content: "https://github.com/delinoio" },
    ],
  },
});
