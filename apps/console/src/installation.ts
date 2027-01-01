// SPDX-License-Identifier: Apache-2.0
import {
  parseGitHubCallback,
  stripCallbackFromAddress,
} from "../products/sandrun/src/github-callback.ts";

/**
 * Captures the GitHub setup handoff once. A malformed callback keeps the
 * initiating organization so the SandRun setup page shows the invalid-address
 * message and restart instructions instead of the Console access-denied page.
 */
export function captureInstallation() {
  if (window.location.pathname !== "/github/setup") return;
  const callback = parseGitHubCallback(window.location.search);
  stripCallbackFromAddress(window.location, window.history);
  try {
    const organizationId = sessionStorage.getItem(
      "console.github.organization",
    );
    sessionStorage.removeItem("console.github.organization");
    if (organizationId) return { organizationId, callback };
  } catch {
    return undefined;
  }
}

export type Installation = ReturnType<typeof captureInstallation>;
