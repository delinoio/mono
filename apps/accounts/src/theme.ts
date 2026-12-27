// SPDX-License-Identifier: Apache-2.0
import { AccountAppearance } from "@delino/accounts-protos/v1/account_pb";

const APPEARANCE_STORAGE_KEY = "delino.appearance";

/** Maps a persisted appearance enum to the DOM theme token value. */
export function appearanceToValue(
  appearance: AccountAppearance,
): "system" | "light" | "dark" {
  switch (appearance) {
    case AccountAppearance.LIGHT:
      return "light";
    case AccountAppearance.DARK:
      return "dark";
    default:
      return "system";
  }
}

/** Maps a UI segmented-control value back to the proto enum. */
export function appearanceFromValue(value: string): AccountAppearance {
  switch (value) {
    case "light":
      return AccountAppearance.LIGHT;
    case "dark":
      return AccountAppearance.DARK;
    default:
      return AccountAppearance.SYSTEM;
  }
}

/** Applies the chosen appearance to the document root and local storage. */
export function applyAppearance(appearance: AccountAppearance): void {
  const mode = appearanceToValue(appearance);
  if (typeof document !== "undefined") {
    if (mode === "system") {
      delete document.documentElement.dataset.theme;
    } else {
      document.documentElement.dataset.theme = mode;
    }
  }
  try {
    if (mode === "system") {
      window.localStorage.removeItem(APPEARANCE_STORAGE_KEY);
    } else {
      window.localStorage.setItem(APPEARANCE_STORAGE_KEY, mode);
    }
  } catch {
    // Storage access can be blocked in restricted browser contexts.
  }
}

/** Restores any saved appearance preference before render. */
export function restoreSavedAppearance(): AccountAppearance {
  try {
    const raw = window.localStorage.getItem(APPEARANCE_STORAGE_KEY);
    if (raw === "light") {
      applyAppearance(AccountAppearance.LIGHT);
      return AccountAppearance.LIGHT;
    }
    if (raw === "dark") {
      applyAppearance(AccountAppearance.DARK);
      return AccountAppearance.DARK;
    }
  } catch {
    // Ignore blocked storage.
  }
  return AccountAppearance.SYSTEM;
}
