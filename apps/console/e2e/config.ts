// SPDX-License-Identifier: Apache-2.0
import { relative, resolve } from "node:path";
import { web } from "@e2e-dev/web";
import type { E2EConfig } from "e2e";
import { qa } from "./state.ts";

export const root = resolve(import.meta.dirname, "../../..");

// The apps link to the public suite. Redirect those links in every e2e tab
// until both apps support configurable suite origins.
function localLinks() {
  function redirect(event: MouseEvent) {
    const link =
      event.target instanceof Element && event.target.closest("a[href]");
    if (!(link instanceof HTMLAnchorElement)) return;
    const url = new URL(link.href);
    if (
      url.origin !== "https://accounts.delino.io" &&
      url.origin !== "https://console.delino.io"
    )
      return;
    url.hostname = url.hostname.replace(".delino.io", ".qa.test");
    url.port = location.port;
    link.href = url.href;
  }
  document.addEventListener("click", redirect, true);
  document.addEventListener("auxclick", redirect, true);
}

export function config(
  cdpEndpoint: () => Promise<string>,
  url: string,
  output: string,
): E2EConfig {
  return {
    projectId: "@apps/console",
    tests: "apps/console/e2e/bug-bash.e2e.ts",
    output: relative(root, output),
    reporters: ["list", "markdown"],
    cache: "off",
    trace: "off",
    secrets: { qaPassword: qa.password },
    targets: [
      {
        engine: web({
          connect: { cdpEndpoint },
          locale: "en-US",
          // The web engine blocks service workers when request headers are configured.
          headers: {},
          initScripts: [localLinks],
        }),
        app: { url },
      },
    ],
  };
}
