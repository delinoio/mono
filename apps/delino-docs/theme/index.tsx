// SPDX-License-Identifier: Apache-2.0
// Keep the brand stylesheet first, as before the `Link` override, so the
// order of the theme and Rspress styles does not change.
import "./index.css";
import "./search-button.css";
import { forwardRef, useLayoutEffect, type ComponentProps } from "react";
import { useI18n, useLang, usePage } from "@rspress/core/runtime";
import {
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
export { SwitchAppearance } from "./compact-appearance";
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
        onClick={() => setFocused(true)}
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
  const t = useI18n();
  const searchLabel = t("searchPlaceholderText");
  const { focused } = props;

  useLayoutEffect(() => {
    if (!focused) return;

    // Rspress 2.1.3 gives its portal input a fixed accessible name.
    // Remove this override when the default panel localizes the name.
    document
      .querySelector(".rp-search-panel__mask input.rp-search-panel__input")
      ?.setAttribute("aria-label", searchLabel);
  }, [focused, searchLabel]);

  return <BaseSearchPanel {...props} />;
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
