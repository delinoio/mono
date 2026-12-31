// SPDX-License-Identifier: Apache-2.0

/** The query parameter that marks a return after losing organization access. */
export const LEFT_ORGANIZATION_PARAM = "left";

/**
 * Takes the organization-loss marker from the address so a reload does not
 * show the notice again.
 */
export function takeLeftOrganizationMarker(): boolean {
  const url = new URL(window.location.href);
  if (!url.searchParams.has(LEFT_ORGANIZATION_PARAM)) return false;
  url.searchParams.delete(LEFT_ORGANIZATION_PARAM);
  window.history.replaceState(
    window.history.state,
    "",
    url.pathname + url.search + url.hash,
  );
  return true;
}
