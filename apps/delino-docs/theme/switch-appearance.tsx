// SPDX-License-Identifier: Apache-2.0
import { type ComponentProps, useContext, useSyncExternalStore } from "react";
import { ThemeContext, useI18n } from "@rspress/core/runtime";
import {
  IconMoon,
  IconSun,
  SvgWrapper,
  type SwitchAppearance as BaseSwitchAppearance,
} from "@rspress/core/theme-original";
import "@rspress/core/dist/theme/components/SwitchAppearance/index.css";

const emptySubscribe = () => () => {};

// Rspress 2.1.3 renders a click-only div. Remove this override when upstream
// supplies a named toggle button with a pressed state.
export function SwitchAppearance({
  onClick,
}: ComponentProps<typeof BaseSwitchAppearance>) {
  const { theme, setTheme } = useContext(ThemeContext);
  const t = useI18n();
  const dark = theme === "dark";
  // Match the light-mode static markup during hydration. Then report the
  // theme that Rspress resolved in the browser.
  const pressed = useSyncExternalStore(
    emptySubscribe,
    () => dark,
    () => false,
  );

  return (
    <button
      type="button"
      className="rp-switch-appearance"
      aria-label={t("themeText")}
      aria-pressed={pressed}
      onClick={() => {
        setTheme?.(dark ? "light" : "dark");
        onClick?.();
      }}
    >
      <SvgWrapper
        aria-hidden="true"
        className="rp-switch-appearance__icon rp-switch-appearance__icon--sun"
        icon={IconSun}
        fill="currentColor"
      />
      <SvgWrapper
        aria-hidden="true"
        className="rp-switch-appearance__icon rp-switch-appearance__icon--moon"
        icon={IconMoon}
        fill="currentColor"
      />
    </button>
  );
}
