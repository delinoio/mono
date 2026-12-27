// SPDX-License-Identifier: Apache-2.0
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { setTimeout as delay } from "node:timers/promises";
import { resolve } from "node:path";
import { chromium, type Page } from "playwright-core";

export const dir = process.argv[2]!;
export const qa = JSON.parse(
  readFileSync(resolve(dir, "state.json"), "utf8"),
) as {
  console: string;
  accounts: string;
  port: number;
  pin: string;
  password: string;
  env: Record<string, string>;
  services: string[];
};

export async function openBrowser(connect = false) {
  const profile = mkdtempSync(resolve(dir, "browser-"));
  const context = await chromium.launchPersistentContext(profile, {
    locale: "en-US",
    args: [
      ...(connect ? ["--remote-debugging-port=0"] : []),
      "--no-proxy-server",
      "--host-resolver-rules=MAP *.qa.test 127.0.0.1, MAP * ~NOTFOUND",
      "--ignore-certificate-errors-spki-list=" + qa.pin,
    ],
    serviceWorkers: "block",
  });
  async function endpoint() {
    // Chromium can publish its CDP port after the Playwright pipe is ready.
    // Wait only for exploration until launch guarantees both are available.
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
  }
  const allowed = new Set([qa.console, qa.accounts, ...Object.values(qa.env)]);
  await context.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (allowed.has(url.origin)) return route.continue();
    if (route.request().isNavigationRequest()) {
      const local = new Map([
        ["https://accounts.delino.io", qa.accounts],
        ["https://console.delino.io", qa.console],
      ]).get(url.origin);
      if (local)
        return route.fulfill({
          status: 302,
          headers: { Location: local + url.pathname + url.search },
        });
    }
    return route.abort();
  });
  return {
    endpoint,
    page: context.pages()[0]!,
    async close() {
      await context.close();
      rmSync(profile, { force: true, recursive: true });
    },
  };
}

export async function login(page: Page, username = "alice") {
  await page.goto(qa.console);
  const user = page
    .locator('input[name="identifier"],input[autocomplete="username"]')
    .first();
  await user.fill(username, { timeout: 15000 });
  await user.press("Enter");
  const password = page.locator('input[type="password"]');
  await password.waitFor({ timeout: 10000 });
  if (new URL(page.url()).origin !== qa.env.PUBLIC_LOGTO_ENDPOINT)
    throw new Error("Unexpected sign-in origin");
  await password.fill(qa.password);
  await password.press("Enter");
  await page.locator("aside select").waitFor({ timeout: 15000 });
}
