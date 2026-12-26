// SPDX-License-Identifier: Apache-2.0 AND MIT
// Includes the Markdown home layout adapted from the Rspress 2.1.6 HomeLayout.
// Copyright (c) 2023-present Bytedance, Inc. and its affiliates.
// See ../i18n/RSPRESS-LICENSE.
// Keep the site stylesheets first, as before the `Link` override, so the
// order of the theme and Rspress styles does not change.
import "./index.css";
import "./nav-focus.css";
import { escapeInAppBrowser } from "delino-ui/in-app-browser";
import { forwardRef, useEffect, type ComponentProps } from "react";
import {
  useFrontmatter,
  useI18n,
  useLang,
  usePage,
  useSite,
  withBase,
  withSiteOrigin,
} from "@rspress/core/runtime";
import {
  HomeBackground,
  Layout as BaseLayout,
  HomeFeature as BaseHomeFeature,
  HomeFooter,
  type HomeLayout as BaseHomeLayout,
  Link as BaseLink,
  LlmsHint as BaseLlmsHint,
} from "@rspress/core/theme-original";
import type { Feature } from "@rspress/core";
import { localizeCrossSiteHref } from "./cross-site-link";
import { HomeHero } from "./home-hero";

export * from "@rspress/core/theme-original";
export { HomeHero };
export { NavHamburger } from "./nav-hamburger";
export { SwitchAppearance } from "./switch-appearance";

export function Layout(props: ComponentProps<typeof BaseLayout>) {
  const lang = useLang();
  const t = useI18n<Record<string, string>>();
  useEffect(() => {
    void escapeInAppBrowser({
      lang,
      messages: {
        "browser.open": t("browser.open"),
        "browser.continue": t("browser.continue"),
        "browser.help": t("browser.help"),
      },
    });
  }, [lang, t]);
  return <BaseLayout {...props} />;
}

// Rspress emits the synthetic 404 page only as HTML. Remove this override
// when the default hint stops advertising Markdown for that page.
//
// Workaround: the Rspress 2.1.3 default hint writes its Markdown preamble
// (`index.md`, every page `.md` file and `llms-full.txt`) in English for every
// language. In the Markdown build this override writes the same line from the
// `llmsHintText` theme text of the page language, which `rspress.config.ts`
// fills from the `llms.hintText` catalog entry, with the same URLs as the
// default hint (the `llms.txt` and `llms-full.txt` files of the page
// language). The HTML hint stays the default one. Remove this branch when
// Rspress localizes the Markdown hint.
export function LlmsHint() {
  const { page } = usePage();
  const { site } = useSite();
  const t = useI18n<{ llmsHintText: string }>();
  if (page?.pageType === "404") {
    return null;
  }
  if (import.meta.env.SSG_MD && page?.routePath) {
    const langPrefix = page.lang === site.lang ? "" : `${page.lang}/`;
    const bundleUrl = (file: string) =>
      withSiteOrigin(withBase(`/${langPrefix}${file}`));
    return (
      <>
        {`> ${t("llmsHintText", {
          llmsTxtUrl: bundleUrl("llms.txt"),
          llmsFullTxtUrl: bundleUrl("llms-full.txt"),
        })}\n\n`}
      </>
    );
  }
  return <BaseLlmsHint />;
}

// Workaround: the Rspress 2.1.3 default `HomeLayout` renders the Markdown of a
// home page (`index.md` and its entry in `llms-full.txt`) with the fixed
// English heading `## Features` above the feature cards and reads no theme
// text. This override renders the same Markdown with the translated
// `featuresHeading` theme text; `rspress.config.ts` fills it from the
// `home.featuresHeading` catalog entry of the page language. It also maps the
// hero action links and the feature card links through
// `localizeCrossSiteHref`, because the default renderer prints raw frontmatter
// URLs and bypasses the theme `Link`, so a translated page would send readers
// to the sibling site's English root. The
// HTML layout shows no such heading.
// Scope: delino-site only. Keep the line structure of the default renderer.
// Remove when the pinned `@rspress/core` localizes this heading.
function HomeLayoutMarkdown() {
  const { frontmatter } = useFrontmatter();
  const t = useI18n<{ featuresHeading: string }>();
  const lang = useLang();
  const hero = frontmatter?.hero;
  const features = frontmatter?.features;
  const lines: string[] = [];
  if (hero) {
    if (hero.name) {
      lines.push(`# ${hero.name}`, "");
    }
    if (hero.text) {
      lines.push(hero.text, "");
    }
    if (hero.tagline) {
      lines.push(`> ${hero.tagline}`, "");
    }
    if (hero.actions && hero.actions.length > 0) {
      lines.push(
        hero.actions
          .map(
            (action: { text: string; link: string }) =>
              `[${action.text}](${localizeCrossSiteHref(action.link, lang)})`,
          )
          .join(" | "),
        "",
      );
    }
  }
  if (features && features.length > 0) {
    lines.push(`## ${t("featuresHeading")}`, "");
    for (const feature of features) {
      const icon = feature.icon ? `${feature.icon} ` : "";
      const title = feature.link
        ? `[${icon}**${feature.title}**](${localizeCrossSiteHref(feature.link, lang)})`
        : `${icon}**${feature.title}**`;
      lines.push(`- ${title}: ${feature.details}`);
    }
    lines.push("");
  }
  return <>{lines.join("\n")}</>;
}

// Workaround: the Rspress 2.1.6 default HTML `HomeLayout` renders no `main`
// landmark, so landmark navigation cannot reach the page content. This export
// renders the default parts in the default order with the hero and the feature
// cards in one `main`. The background and the footer stay outside it.
// Scope: delino-site only.
// Remove when the pinned `@rspress/core` renders a `main` on its home page.
export function HomeLayout({
  beforeHero,
  afterHero,
  beforeFeatures,
  afterFeatures,
  beforeHeroActions,
  afterHeroActions,
}: ComponentProps<typeof BaseHomeLayout>) {
  if (import.meta.env.SSG_MD) return <HomeLayoutMarkdown />;
  return (
    <>
      <HomeBackground />
      <main>
        {beforeHero}
        <HomeHero
          beforeHeroActions={beforeHeroActions}
          afterHeroActions={afterHeroActions}
        />
        {afterHero}
        {beforeFeatures}
        <HomeFeature />
        {afterFeatures}
      </main>
      <HomeFooter />
    </>
  );
}

// Workaround: the Rspress 2.1.6 stock `HomeFeature` navigates a linked feature
// card to its raw frontmatter `link` through `useLinkNavigate`, so it bypasses
// the theme `Link` below and a translated home page would send readers to the
// sibling site's English root. This export renders the stock component with
// every feature link mapped through `localizeCrossSiteHref` for the page
// language; order, content and layout of the cards stay those of the
// frontmatter, which stays unchanged. The default `HomeLayout` renders this
// export, and `HomeLayoutMarkdown` above applies the same mapping to the
// Markdown output.
// Scope: delino-site only. A card without `link` stays unlinked.
// Remove when the pinned `@rspress/core` navigates feature cards through the
// theme `Link` or exposes a link hook.
export function HomeFeature(props: ComponentProps<typeof BaseHomeFeature>) {
  const { frontmatter } = useFrontmatter();
  const lang = useLang();
  const features: Feature[] | undefined =
    props.features ?? frontmatter?.features;
  return (
    <BaseHomeFeature
      {...props}
      features={features?.map((feature) =>
        feature.link
          ? { ...feature, link: localizeCrossSiteHref(feature.link, lang) }
          : feature,
      )}
    />
  );
}

// Workaround: the marketing site has no documentation search (docs.delino.io
// owns it), but the Rspress 2.1.3 default theme `Nav` mounts `<Search />`
// unconditionally and ignores `themeConfig.search`. Exporting `Search` here
// takes precedence over the re-exported theme-original `Search`, so the nav
// renders no search button and no Ctrl/Cmd+K handler is registered.
// Scope: delino-site only; delino-docs keeps the built-in search.
// Remove when the pinned `@rspress/core` honours `themeConfig.search: false`
// in the default `Nav`.
export function Search() {
  return null;
}

// Links to Delino Docs keep the language of the current page. The default
// theme renders navigation items, home hero actions and Markdown links
// through this export, so it covers the links of translated pages, whose
// frontmatter keeps the English URL unchanged.
export const Link = forwardRef<
  HTMLAnchorElement,
  ComponentProps<typeof BaseLink>
>(({ href, "aria-label": ariaLabel, ...props }, ref) => {
  const lang = useLang();
  // Rspress 2.1.3 gives the 404 home link a fixed English label. Let its
  // localized text name the link until Rspress removes that label.
  const hasDefaultNotFoundLabel =
    props.className === "rp-not-found__home-link" && ariaLabel === "go to home";
  return (
    <BaseLink
      {...props}
      aria-label={hasDefaultNotFoundLabel ? undefined : ariaLabel}
      href={href === undefined ? undefined : localizeCrossSiteHref(href, lang)}
      ref={ref}
    />
  );
});
Link.displayName = "Link";
