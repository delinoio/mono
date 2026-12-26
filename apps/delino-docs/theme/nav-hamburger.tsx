// SPDX-License-Identifier: Apache-2.0 AND MIT
// Adapted from the Rspress 2.1.6 NavHamburger.
// Copyright (c) 2023-present Bytedance, Inc. and its affiliates.
// See ../i18n/RSPRESS-LICENSE. Includes Delino Site's compact navigation behavior.
import { type ComponentProps, useEffect, useId, useRef, useState } from "react";
import { isEqualPath, useI18n } from "@rspress/core/runtime";
import {
  IconSmallMenu,
  SocialLinks,
  SvgWrapper,
  type NavHamburger as BaseNavHamburger,
} from "@rspress/core/theme-original";
import { NavVersions } from "@rspress/core/dist/theme/components/Nav/NavMenu.js";
import { useNavScreen } from "@rspress/core/dist/theme/components/NavHamburger/useNavScreen.js";
import {
  NavScreen,
  NavScreenDivider,
} from "@rspress/core/dist/theme/components/NavScreen/index.js";
import { NavScreenAppearance } from "@rspress/core/dist/theme/components/NavScreen/NavScreenAppearance.js";
import { NavScreenLangs } from "@rspress/core/dist/theme/components/NavScreen/NavScreenLangs.js";
import "@rspress/core/dist/theme/components/NavHamburger/index.css";
import "@rspress/core/dist/theme/components/HoverGroup/index.css";
import "./compact-nav.css";

// The patched `NavScreenLangs` handles Escape only for focus inside its own
// disclosure. When focus is on another control of the compact menu, the panel
// handler would close the whole menu first, so it collapses an expanded
// Languages disclosure through its own toggle instead. The selector matches
// the trigger class from the Rspress patch. Remove this helper when the
// disclosure handles Escape for the whole panel upstream.
const EXPANDED_LANGUAGES_TRIGGER = '.rp-nav-screen-langs[aria-expanded="true"]';

function collapseExpandedLanguages(panel: Element): boolean {
  const languages = panel.querySelector<HTMLButtonElement>(
    EXPANDED_LANGUAGES_TRIGGER,
  );
  if (!languages) return false;
  languages.click();
  languages.focus();
  return true;
}

// Whether a click on `link` opens another tab or window, so the current page
// and its open popup stay in place. A modified primary click and a non-primary
// button leave the browser default alone, and a `target` other than the
// current browsing context opens a new one. Remove this helper when the
// pinned Rspress popup keeps itself open for these activations.
function opensAnotherContext(event: MouseEvent, link: Element): boolean {
  const target = link.getAttribute("target")?.trim().toLowerCase();
  return (
    event.button !== 0 ||
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey ||
    (Boolean(target) && !["_self", "_parent", "_top"].includes(target ?? ""))
  );
}

// Whether `link` leads to the URL that is already open. `isEqualPath` ignores
// the `.html` and `/index` suffixes that Rspress may write into the address
// bar.
function leadsToCurrentUrl(link: HTMLAnchorElement): boolean {
  return (
    link.origin === window.location.origin &&
    isEqualPath(link.pathname, window.location.pathname) &&
    link.search === window.location.search &&
    link.hash === window.location.hash
  );
}

// Rspress 2.1.3 hard-codes the button names and renders the compact controls
// outside keyboard order. Remove this override when upstream localizes the
// header buttons and puts their controls after the trigger in keyboard order.
export function NavHamburger(props: ComponentProps<typeof BaseNavHamburger>) {
  const t = useI18n<{ navMenuLabel: string }>();
  const label = t("navMenuLabel");
  const screenId = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const { isScreenOpen, toggleScreen, closeScreen } = useNavScreen();

  return (
    <>
      <div
        className="docs-nav-screen"
        onBlur={(event) => {
          if (
            event.relatedTarget &&
            !event.currentTarget.contains(event.relatedTarget)
          ) {
            closeScreen();
          }
        }}
        onKeyDown={(event) => {
          if (event.key === "Escape" && isScreenOpen) {
            event.preventDefault();
            if (collapseExpandedLanguages(event.currentTarget)) return;
            closeScreen();
            trigger.current?.focus();
          }
        }}
      >
        <button
          ref={trigger}
          type="button"
          aria-label={label}
          aria-expanded={isScreenOpen}
          aria-controls={isScreenOpen ? screenId : undefined}
          className={`rp-nav-hamburger rp-nav-hamburger__sm${isScreenOpen ? " rp-nav-hamburger--active" : ""}`}
          onClick={toggleScreen}
        >
          <SvgWrapper
            aria-hidden="true"
            icon={IconSmallMenu}
            width={20}
            height={20}
          />
        </button>
        {isScreenOpen && (
          <div
            id={screenId}
            // Rspress NavScreen stops click propagation and only closes when
            // the pathname or hash changes, so activating the link of the page
            // that is already open would keep the menu and its body scroll
            // lock. Capture runs before that stop; modified and non-primary
            // clicks keep opening a new tab or window and leave the menu open.
            onClickCapture={(event) => {
              if (
                event.defaultPrevented ||
                event.button !== 0 ||
                event.metaKey ||
                event.ctrlKey ||
                event.shiftKey ||
                event.altKey
              ) {
                return;
              }
              const link =
                event.target instanceof Element
                  ? event.target.closest<HTMLAnchorElement>("a[href]")
                  : null;
              if (link && !link.hasAttribute("target")) {
                closeScreen();
                // Closing unmounts the focused link before its own click
                // handler runs, so the browser would follow the `href` and
                // reload the page that is already open, which drops focus to
                // the document body. Stay on the page and return focus to the
                // trigger. Another page keeps its own behavior.
                if (leadsToCurrentUrl(link)) {
                  event.preventDefault();
                  trigger.current?.focus();
                }
              }
            }}
          >
            <NavScreen
              {...props}
              isScreenOpen={isScreenOpen}
              toggleScreen={toggleScreen}
            />
          </div>
        )}
      </div>
      <MediumNav label={label} />
    </>
  );
}

// Must match the `.docs-nav-popover` media query in compact-nav.css.
const MEDIUM_NAV_QUERY = "(768px < width <= 1280px)";

function MediumNav({ label }: { label: string }) {
  const popupId = useId();
  const disclosure = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  // Whether the popup was open when the current touch began. A touch tap
  // emulates mouseenter before click, so by the click the hover handler has
  // already opened the popup and `open` no longer says what the tap saw.
  const openAtTouchStart = useRef<boolean | null>(null);

  useEffect(() => {
    if (!open) return;

    function dismissOutside(event: PointerEvent) {
      if (
        event.target instanceof Node &&
        !disclosure.current?.contains(event.target)
      ) {
        setOpen(false);
      }
    }

    // Hover can open the popup while focus stays on a page link outside the
    // disclosure, where the React onKeyDown below never sees Escape. Skip
    // events that handler already consumed.
    function dismissWithEscape(event: KeyboardEvent) {
      if (event.key === "Escape" && !event.defaultPrevented) {
        setOpen(false);
      }
    }

    document.addEventListener("pointerdown", dismissOutside);
    document.addEventListener("keydown", dismissWithEscape);
    return () => {
      document.removeEventListener("pointerdown", dismissOutside);
      document.removeEventListener("keydown", dismissWithEscape);
    };
  }, [open]);

  // Leaving the medium range hides the popover without unmounting it, so reset
  // the open state; otherwise returning to the range shows a stale open menu.
  useEffect(() => {
    const query = window.matchMedia(MEDIUM_NAV_QUERY);
    function resetOutsideRange(event: MediaQueryListEvent) {
      if (!event.matches) {
        setOpen(false);
      }
    }
    query.addEventListener("change", resetOutsideRange);
    return () => query.removeEventListener("change", resetOutsideRange);
  }, []);

  return (
    <div
      ref={disclosure}
      className="docs-nav-popover"
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={(event) => {
        if (!event.currentTarget.contains(document.activeElement)) {
          setOpen(false);
        }
      }}
      onBlur={(event) => {
        if (
          event.relatedTarget &&
          !event.currentTarget.contains(event.relatedTarget)
        ) {
          setOpen(false);
        }
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape" && open) {
          event.preventDefault();
          if (collapseExpandedLanguages(event.currentTarget)) return;
          setOpen(false);
          trigger.current?.focus();
        }
      }}
    >
      <button
        ref={trigger}
        type="button"
        aria-label={label}
        aria-expanded={open}
        aria-controls={popupId}
        className="rp-nav-hamburger rp-nav-hamburger__md"
        onPointerDown={(event) => {
          openAtTouchStart.current =
            event.pointerType === "touch" ? open : null;
        }}
        // A canceled touch produces no click to consume the stored state, so
        // drop it here; otherwise a later keyboard click would apply it.
        onPointerCancel={() => {
          openAtTouchStart.current = null;
        }}
        onClick={(event) => {
          const wasOpenAtTouchStart = openAtTouchStart.current;
          openAtTouchStart.current = null;
          // Keyboard activation (detail 0) never follows a touch tap, so it
          // ignores any stored touch state and toggles.
          if (event.detail === 0) {
            setOpen(!open);
            return;
          }
          if (wasOpenAtTouchStart !== null) {
            // A touch tap toggles from the state the tap started in.
            setOpen(!wasOpenAtTouchStart);
            return;
          }
          // A mouse click can follow hover opening, so it keeps the popup open.
          setOpen(true);
        }}
      >
        <SvgWrapper aria-hidden="true" icon={IconSmallMenu} />
      </button>
      <div
        id={popupId}
        inert={!open}
        className={`rp-hover-group rp-hover-group--right${open ? "" : " rp-hover-group--hidden"}`}
        onClick={(event) => {
          const link =
            event.target instanceof Element
              ? event.target.closest("a[href]")
              : null;
          if (!link || opensAnotherContext(event.nativeEvent, link)) return;
          setOpen(false);
        }}
      >
        <div className="rp-nav-menu__others-mobile__container rp-nav-hamburger__md__hover-group">
          <NavScreenAppearance />
          <NavVersions />
          {open && <NavScreenLangs />}
          <NavScreenDivider />
          <SocialLinks />
        </div>
      </div>
    </div>
  );
}
