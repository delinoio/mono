// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { CHAIN_KEY } from "./run-fixture.ts";

const cases = [
  { width: 1280, lang: "ko" },
  { width: 1280, lang: "fr" },
  { width: 390, lang: "ko" },
  { width: 390, lang: "fr" },
] as const;

describe("SandFlow initial translation loading", () => {
  for (const { width, lang } of cases) {
    test(`shows loading while the initial ${lang} translation is pending at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 600 });
      let release!: () => void;
      const gate = new Promise<void>((resolve) => {
        release = resolve;
      });
      let requested = false;
      await browser.route(
        `**/*products_sandflow_i18n_messages_${lang}_json.js`,
        async (route) => {
          requested = true;
          await gate;
          await route.abort();
        },
      );

      try {
        await app.open("/");
        await browser.evaluate(
          ({ key, lang }) => {
            sessionStorage.setItem(key, "two");
            localStorage.setItem(
              "delino.language.selection",
              JSON.stringify({ lang, generation: Date.now() }),
            );
            return null;
          },
          { key: CHAIN_KEY, lang },
        );
        await app.open("/orgs/acme/sandflow");
        await expect.poll(() => requested).toBe(true);
        const status = screen.getByRole("status", "Loading…");
        await expect(status).toBeVisible();
        await expect(status).toHaveAttribute("aria-busy", "true");
        await expect(
          screen.getByRole("button", { name: "Edit", exact: true }),
        ).toHaveCount(0);

        release();
        await expect(
          screen.getByRole("button", { name: "Edit", exact: true }),
        ).toBeVisible();
        await expect(status).toHaveCount(0);
        await expect(
          browser.locator(".dui-host-banner [role=alert]"),
        ).toBeVisible();
      } finally {
        release();
      }
    });
  }
});
