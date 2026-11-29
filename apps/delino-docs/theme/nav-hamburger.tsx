// SPDX-License-Identifier: MIT
// Adapted from Rspress 2.1.3 NavHamburger.
// Copyright (c) 2023-present Bytedance, Inc. and its affiliates.
// See ../i18n/RSPRESS-LICENSE.
import { type ComponentProps } from "react";
import { createPortal } from "react-dom";
import { useI18n } from "@rspress/core/runtime";
import {
  IconSmallMenu,
  SocialLinks,
  SvgWrapper,
  useHoverGroup,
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

// Rspress 2.1.3 hard-codes the accessible names of the two header buttons.
// Keep the upstream screen and popup behavior until Rspress supports a
// localized header name that is separate from the sidebar menu name.
export function NavHamburger(props: ComponentProps<typeof BaseNavHamburger>) {
  const t = useI18n<{ navMenuLabel: string }>();
  const label = t("navMenuLabel");
  const { isScreenOpen, toggleScreen } = useNavScreen();
  const { handleMouseEnter, handleMouseLeave, hoverGroup } = useHoverGroup({
    position: "right",
    customChildren: (
      <div className="rp-nav-menu__others-mobile__container">
        <div className="rp-nav-hamburger__md__hover-group">
          <NavScreenAppearance />
          <NavVersions />
          <NavScreenLangs />
          <NavScreenDivider />
          <SocialLinks />
        </div>
      </div>
    ),
  });
  const activeClass = isScreenOpen ? " rp-nav-hamburger--active" : "";

  return (
    <>
      {isScreenOpen &&
        createPortal(
          <NavScreen
            {...props}
            isScreenOpen={isScreenOpen}
            toggleScreen={toggleScreen}
          />,
          document.getElementById("__rspress_modal_container")!,
        )}
      <button
        type="button"
        aria-label={label}
        className={`rp-nav-hamburger rp-nav-hamburger__sm${activeClass}`}
        onClick={toggleScreen}
      >
        <SvgWrapper icon={IconSmallMenu} width={20} height={20} />
      </button>
      <button
        type="button"
        aria-label={label}
        className={`rp-nav-hamburger rp-nav-hamburger__md${activeClass}`}
        onClick={handleMouseEnter}
        onMouseEnter={handleMouseEnter}
        onMouseLeave={handleMouseLeave}
      >
        <SvgWrapper icon={IconSmallMenu} />
        {hoverGroup}
      </button>
    </>
  );
}
