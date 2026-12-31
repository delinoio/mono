// SPDX-License-Identifier: Apache-2.0
import { matchesMedia } from "../../../src/shared/use-media-query.ts";

export { useMediaQuery } from "../../../src/shared/use-media-query.ts";

/** Compact mobile viewport media query, aligned with `delino-ui` AppShell. */
export const COMPACT_VIEWPORT_QUERY = "(max-width: 760px)";

/** Compact or coarse-pointer media query where autoFocus opens a soft keyboard. */
export const COARSE_OR_COMPACT_QUERY = "(max-width: 760px), (pointer: coarse)";

/**
 * Returns whether an input should auto-focus on mount. Disabled on compact
 * viewports and coarse pointers so opening a session does not cover the page
 * with a mobile soft keyboard.
 */
export function shouldAutoFocus(): boolean {
  return !matchesMedia(COARSE_OR_COMPACT_QUERY);
}
