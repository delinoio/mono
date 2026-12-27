// SPDX-License-Identifier: Apache-2.0
import { existsSync, mkdtempDisposableSync, readFileSync } from "node:fs";
import { setTimeout as delay } from "node:timers/promises";
import { resolve } from "node:path";
import { chromium } from "playwright-core";
import { dir, qa } from "./state.ts";

export async function openBrowser(resources: AsyncDisposableStack) {
  const { path: profile } = resources.use(
    mkdtempDisposableSync(resolve(dir, "browser-")),
  );
  const origins = [qa.console, qa.accounts, ...Object.values(qa.env)];
  resources.use(
    await chromium.launchPersistentContext(profile, {
      args: [
        "--remote-debugging-port=0",
        // Every e2e context must be isolated, including restored exploration sessions.
        // Only the stack can bypass the unresolvable proxy, even on loopback.
        "--proxy-server=http://blocked.invalid",
        "--proxy-bypass-list=<-loopback>;" + origins.join(";"),
        "--host-resolver-rules=MAP *.qa.test 127.0.0.1, MAP * ~NOTFOUND",
        "--ignore-certificate-errors-spki-list=" + qa.pin,
      ],
    }),
  );
  return async function endpoint() {
    // Chromium can publish its CDP port after the Playwright pipe is ready.
    // Wait until launch guarantees both are available.
    const file = resolve(profile, "DevToolsActivePort");
    const deadline = Date.now() + 5000;
    while (Date.now() < deadline) {
      if (existsSync(file)) {
        const [port, path] = readFileSync(file, "utf8").split("\n");
        if (port && path) return `ws://127.0.0.1:${port}${path}`;
      }
      await delay(50);
    }
    throw new Error("Chromium did not publish its debugging endpoint");
  };
}
