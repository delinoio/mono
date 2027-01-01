// SPDX-License-Identifier: Apache-2.0

import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("GitHub setup callback", () => {
  for (const [name, query] of [
    ["without a code", "installation_id=51000001&state=mock-state"],
    [
      "with installation ID zero",
      "installation_id=0&code=e2e_code&state=mock-state",
    ],
    [
      "with an installation ID above the signed int64 limit",
      "installation_id=9223372036854775808&code=e2e_code&state=mock-state",
    ],
  ] as const) {
    test(`shows restart instructions for a callback ${name}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width: 1280, height: 900 });
      await app.open("/orgs/acme/sandrun/integrations");
      await browser.evaluate((setupQuery) => {
        window.navigation.addEventListener(
          "navigate",
          (event) => {
            const destination = new URL(event.destination.url);
            if (destination.origin !== "https://github.com") return;
            event.preventDefault();
            setTimeout(() => {
              window.location.assign(`/github/setup?${setupQuery}`);
            }, 0);
          },
          { once: true },
        );
        return null;
      }, query);
      await screen.getByRole("button", "Connect GitHub").tap();

      await expect(screen.getByRole("main").getByRole("alert")).toContainText(
        "The address has no GitHub installation details. Start the installation again from your organization's integrations.",
      );
      await expect(browser).toHaveURL("/github/setup");
      await expect(
        screen.getByRole("combobox", "SandRun organization"),
      ).toBeHidden();
      await expect(
        screen.getByRole("button", "Link installation"),
      ).toBeHidden();
    });
  }
});
