// SPDX-License-Identifier: Apache-2.0
import { createContext, type ComponentProps, useContext } from "react";
import { ThemeContext, useI18n } from "@rspress/core/runtime";
import {
  IconMoon,
  IconSun,
  SvgWrapper,
  SwitchAppearance as BaseSwitchAppearance,
} from "@rspress/core/theme-original";

export const CompactNavigationContext = createContext(false);

// Rspress 2.1.3 renders a click-only div. Remove this compact override when
// upstream supplies a keyboard-accessible, named appearance switch.
export function SwitchAppearance(
  props: ComponentProps<typeof BaseSwitchAppearance>,
) {
  return useContext(CompactNavigationContext) ? (
    <CompactAppearance {...props} />
  ) : (
    <BaseSwitchAppearance {...props} />
  );
}

function CompactAppearance({
  onClick,
}: ComponentProps<typeof BaseSwitchAppearance>) {
  const { theme, setTheme } = useContext(ThemeContext);
  const t = useI18n();
  const dark = theme === "dark";

  return (
    <button
      type="button"
      className="rp-switch-appearance"
      aria-label={t("themeText")}
      aria-pressed={dark}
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
