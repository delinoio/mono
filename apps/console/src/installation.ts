// SPDX-License-Identifier: Apache-2.0
import {
  parseGitHubCallback,
  stripCallbackFromAddress,
} from "@console/sandrun/github-callback";

export function captureInstallation() {
  if (window.location.pathname !== "/github/setup") return;
  const callback = parseGitHubCallback(window.location.search);
  stripCallbackFromAddress(window.location, window.history);
  try {
    const organizationId = sessionStorage.getItem(
      "console.github.organization",
    );
    sessionStorage.removeItem("console.github.organization");
    if (organizationId && callback) return { organizationId, callback };
  } catch {
    return undefined;
  }
}

export type Installation = ReturnType<typeof captureInstallation>;
