// SPDX-License-Identifier: Apache-2.0 AND MIT
// Includes the Markdown home layout adapted from the Rspress 2.1.6 HomeLayout.
// Copyright (c) 2023-present Bytedance, Inc. and its affiliates.
// See ../i18n/RSPRESS-LICENSE.
// Keep the brand stylesheet first, as before the `Link` override, so the
// order of the theme and Rspress styles does not change.
import "./index.css";
import "./search-button.css";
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
  Layout as BaseLayout,
  HomeFeature as BaseHomeFeature,
  HomeLayout as BaseHomeLayout,
  Link as BaseLink,
  LlmsHint as BaseLlmsHint,
  SearchButton as BaseSearchButton,
  SearchPanel as BaseSearchPanel,
  IconSearch,
  SvgWrapper,
  type SearchButtonProps,
  type SearchPanelProps,
} from "@rspress/core/theme-original";
import type { Feature } from "@rspress/core";
import { localizeCrossSiteHref } from "./cross-site-link";

export * from "@rspress/core/theme-original";
export { SwitchAppearance } from "./switch-appearance";
export { NavHamburger } from "./nav-hamburger";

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

// Rspress 2.1.3 renders the mobile search icon in a click-only div.
// Keep its desktop button and use a native button for mobile. Remove this
// override and its stylesheet when Rspress makes the mobile trigger accessible.
export function SearchButton({ setFocused }: SearchButtonProps) {
  const t = useI18n();

  return (
    <>
      <BaseSearchButton setFocused={setFocused} />
      <button
        type="button"
        className="rp-search-button--mobile"
        aria-label={t("searchPlaceholderText")}
        onClick={(event) => setFocused(true, event.currentTarget)}
      >
        <span aria-hidden="true">
          <SvgWrapper icon={IconSearch} />
        </span>
      </button>
    </>
  );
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

export function SearchPanel(props: SearchPanelProps) {
  const t = useI18n<{ searchClearLabel: string }>();
  return <BaseSearchPanel {...props} clearLabel={t("searchClearLabel")} />;
}

// Workaround: the Rspress 2.1.3 default `HomeLayout` renders the Markdown of a
// home page (`index.md` and its entry in `llms-full.txt`) from raw frontmatter
// URLs, so it bypasses the theme `Link` below and a translated page would link
// to the sibling site's English root. The default renderer also writes the
// fixed English heading `## Features` above the feature cards. This override
// renders the same Markdown with every hero action link and feature card link
// mapped through `localizeCrossSiteHref` for the page language, and with the
// `featuresHeading` theme text, which `rspress.config.ts` fills from the
// `home.featuresHeading` catalog entry of the page language. The HTML layout
// stays the default one. Source frontmatter stays unchanged.
// Scope: delino-docs only. Keep the line structure of the default renderer.
// Remove when the pinned `@rspress/core` renders Markdown links through the
// theme `Link` or exposes a link hook, and localizes the heading.
function HomeLayoutMarkdown() {
  const { frontmatter } = useFrontmatter();
  const lang = useLang();
  const t = useI18n<{ featuresHeading: string }>();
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

export function HomeLayout(props: ComponentProps<typeof BaseHomeLayout>) {
  return import.meta.env.SSG_MD ? (
    <HomeLayoutMarkdown />
  ) : (
    <BaseHomeLayout {...props} />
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
// Scope: delino-docs only. A card without `link` stays unlinked.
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

// Links to Delino Site keep the language of the current page. The default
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
