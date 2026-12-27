// SPDX-License-Identifier: Apache-2.0
import { useCallback, useEffect, useState } from "react";

export enum ThemePreference {
  System = "system",
  Light = "light",
  Dark = "dark",
}

const STORAGE_KEY = "delino.theme";

function readStoredTheme(): ThemePreference {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (
      raw === ThemePreference.Light ||
      raw === ThemePreference.Dark ||
      raw === ThemePreference.System
    ) {
      return raw;
    }
  } catch {
    // Storage may be unavailable in restricted environments.
  }
  return ThemePreference.System;
}

export function applyTheme(theme: ThemePreference) {
  const root = document.documentElement;
  if (theme === ThemePreference.System) {
    root.removeAttribute("data-theme");
  } else {
    root.setAttribute("data-theme", theme);
  }
}

export function initTheme(): ThemePreference {
  const theme = readStoredTheme();
  applyTheme(theme);
  return theme;
}

export function useThemePreference() {
  const [theme, setThemeState] = useState<ThemePreference>(readStoredTheme);

  useEffect(() => {
    applyTheme(theme);
  }, [theme]);

  const setTheme = useCallback((next: ThemePreference) => {
    setThemeState(next);
    applyTheme(next);
    try {
      window.localStorage.setItem(STORAGE_KEY, next);
    } catch {
      // Keep the active preference in memory when storage fails.
    }
  }, []);

  return { theme, setTheme };
}
