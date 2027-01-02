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

/**
 * The last saved appearance of this page load. It replaces the stored value when
 * the browser blocks reads, or when the last write failed, so that discarding a
 * preview still restores the saved value.
 */
let lastSavedAppearance = AccountAppearance.SYSTEM;

/** True while storage can hold an older value than `lastSavedAppearance`. */
let storageIsStale = false;

/** True while an unsaved appearance preview is shown on the open page. */
let previewIsActive = false;

function showAppearance(appearance: AccountAppearance): void {
  if (typeof document === "undefined") return;
  const mode = appearanceToValue(appearance);
  if (mode === "system") {
    delete document.documentElement.dataset.theme;
  } else {
    document.documentElement.dataset.theme = mode;
  }
}

/** Shows an appearance on the document root without saving it. */
export function previewAppearance(appearance: AccountAppearance): void {
  previewIsActive = true;
  showAppearance(appearance);
}

/** Reports whether an unsaved appearance preview is currently shown. */
export function hasActiveAppearancePreview(): boolean {
  return previewIsActive;
}

/** Stores a saved appearance for the next load without showing it. */
export function storeSavedAppearance(appearance: AccountAppearance): void {
  lastSavedAppearance = appearance;
  const mode = appearanceToValue(appearance);
  try {
    if (mode === "system") {
      window.localStorage.removeItem(APPEARANCE_STORAGE_KEY);
    } else {
      window.localStorage.setItem(APPEARANCE_STORAGE_KEY, mode);
    }
    storageIsStale = false;
  } catch {
    // Storage can be blocked in restricted browser contexts, or be full while
    // reads still work.
    storageIsStale = true;
  }
}

/** Applies a saved appearance to the document root and local storage. */
export function applyAppearance(appearance: AccountAppearance): void {
  previewIsActive = false;
  showAppearance(appearance);
  storeSavedAppearance(appearance);
}

/**
 * Shows the saved appearance again: before the first render, and when an
 * unsaved preview is discarded.
 */
export function restoreSavedAppearance(): AccountAppearance {
  previewIsActive = false;
  let saved = lastSavedAppearance;
  if (!storageIsStale) {
    try {
      const raw = window.localStorage.getItem(APPEARANCE_STORAGE_KEY);
      saved = appearanceFromValue(raw ?? "system");
    } catch {
      // Ignore blocked storage.
    }
  }
  showAppearance(saved);
  return saved;
}
