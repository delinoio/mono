// SPDX-License-Identifier: Apache-2.0
import { existsSync, statSync } from "node:fs";

if (existsSync(new URL("./dist/404.html", import.meta.url))) {
  throw new Error("dist/404.html disables the Cloudflare Pages SPA fallback.");
}

if (
  !statSync(new URL("./dist/index.html", import.meta.url), {
    throwIfNoEntry: false,
  })?.isFile()
) {
  throw new Error(
    "Missing dist/index.html. Build delino-accounts before checking Pages output.",
  );
}
