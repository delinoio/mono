// SPDX-License-Identifier: Apache-2.0 AND MIT
// Adapted from the Rspress 2.1.6 SwitchAppearance.
// Copyright (c) 2023-present Bytedance, Inc. and its affiliates.
// See ../i18n/RSPRESS-LICENSE.
import {
  useContext,
  useLayoutEffect,
  useSyncExternalStore,
  type ComponentProps,
} from "react";
import { ThemeContext, useI18n } from "@rspress/core/runtime";
import {
  IconMoon,
  IconSun,
  SvgWrapper,
  type SwitchAppearance as BaseSwitchAppearance,
} from "@rspress/core/theme-original";
import "@rspress/core/dist/theme/components/SwitchAppearance/index.css";

const emptySubscribe = () => () => {};

type Appearance = "light" | "dark";

// The selection made by the toggle in this page, with the Rspress theme it
// replaced. Rspress persists the selection in localStorage and derives its
// context theme from the stored value only. When that write fails (quota,
// blocked storage), the context theme stays unchanged although `setTheme`
// already switched the document class. Keeping the selection here keeps the
// pressed state, the document and the next action in agreement. The module
// state is shared by the desktop and both compact toggles. The selection
// applies only while the Rspress theme equals the one it replaced. The first
// different Rspress theme (a persisted selection, a storage event or a system
// preference change) retires it, so it cannot take effect again when the theme
// later returns to the replaced value. Remove this workaround when Rspress
// keeps the selection in memory after a rejected write.
type Selection = { value: Appearance; replaced: Appearance };

let selection: Selection | null = null;
const listeners = new Set<() => void>();

function subscribeSelection(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function getSelection() {
  return selection;
}

function getServerSelection() {
  return null;
}

function setSelection(next: Selection | null) {
  selection = next;
  for (const listener of listeners) listener();
}

function retireSelection(theme: string | undefined) {
  if (selection !== null && selection.replaced !== theme) setSelection(null);
}

// Rspress 2.1.3 uses a click-only div. This site override keeps its icons
// and theme state. Remove it when the upstream switch is a named toggle
// button and the compact navigation can render it outside its trigger.
export function SwitchAppearance({
  onClick,
}: ComponentProps<typeof BaseSwitchAppearance>) {
  const { theme, setTheme } = useContext(ThemeContext);
  const t = useI18n<{ darkModeLabel: string }>();
  const selected = useSyncExternalStore(
    subscribeSelection,
    getSelection,
    getServerSelection,
  );
  // The desktop toggle stays mounted at every width, so it sees each theme
  // change also while the compact menus are closed.
  useLayoutEffect(() => {
    retireSelection(theme);
  }, [selected, theme]);
  const dark =
    (selected !== null && selected.replaced === theme
      ? selected.value
      : theme) === "dark";
  // The static HTML uses light mode. Match it during hydration so React
  // updates the pressed state when the browser resolves the current theme.
  const pressed = useSyncExternalStore(
    emptySubscribe,
    () => dark,
    () => false,
  );

  return (
    <button
      type="button"
      className="rp-switch-appearance"
      aria-label={t("darkModeLabel")}
      aria-pressed={pressed}
      onClick={() => {
        // The site uses the Rspress default with appearance animation off.
        const next: Appearance = dark ? "light" : "dark";
        setTheme?.(next);
        setSelection({
          value: next,
          replaced: theme === "dark" ? "dark" : "light",
        });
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
