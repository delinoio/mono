// SPDX-License-Identifier: Apache-2.0 AND MIT
// Includes the Markdown home layout adapted from Rspress 2.1.3 HomeLayout.
// Copyright (c) 2023-present Bytedance, Inc. and its affiliates.
// See ../i18n/RSPRESS-LICENSE.
// Keep the brand stylesheet first, as before the `Link` override, so the
// order of the theme and Rspress styles does not change.
import "./index.css";
import "./search-button.css";
import { forwardRef, type ComponentProps } from "react";
import {
  useFrontmatter,
  useI18n,
  useLang,
  usePage,
} from "@rspress/core/runtime";
import {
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
import { localizeCrossSiteHref } from "./cross-site-link";

export * from "@rspress/core/theme-original";
export { SwitchAppearance } from "./switch-appearance";
export { NavHamburger } from "./nav-hamburger";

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
export function LlmsHint() {
  const { page } = usePage();
  return page?.pageType === "404" ? null : <BaseLlmsHint />;
}

export function SearchPanel(props: SearchPanelProps) {
  const t = useI18n<{ searchClearLabel: string }>();
  return <BaseSearchPanel {...props} clearLabel={t("searchClearLabel")} />;
}

// Workaround: the Rspress 2.1.3 default `HomeLayout` renders the Markdown of a
// home page (`index.md` and its entry in `llms-full.txt`) from raw frontmatter
// URLs, so it bypasses the theme `Link` below and a translated page would link
// to the sibling site's English root. This override renders the same Markdown
// with every hero action link mapped through `localizeCrossSiteHref` for the
// page language. The HTML layout stays the default one. Source frontmatter
// stays unchanged.
// Scope: delino-docs only. Keep the line structure of the default renderer.
// Remove when the pinned `@rspress/core` renders Markdown links through the
// theme `Link` or exposes a link hook.
function HomeLayoutMarkdown() {
  const { frontmatter } = useFrontmatter();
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
    lines.push("## Features", "");
    for (const feature of features) {
      const icon = feature.icon ? `${feature.icon} ` : "";
      const title = feature.link
        ? `[${icon}**${feature.title}**](${feature.link})`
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
