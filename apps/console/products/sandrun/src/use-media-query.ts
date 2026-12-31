// SPDX-License-Identifier: Apache-2.0
import { useMediaQuery } from "../../../src/shared/use-media-query.ts";

/** Viewport query matching the mobile layout breakpoint in `index.css`. */
export const MOBILE_TABLE_QUERY = "(max-width: 760px)";

/** Whether wide data tables should render as stacked mobile cards. */
export function useMobileTableLayout(): boolean {
  return useMediaQuery(MOBILE_TABLE_QUERY);
}
