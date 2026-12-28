// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import workspace from "../../../package.json" with { type: "json" };
import registry from "../i18n/locales.json" with { type: "json" };

describe("Gateway installation prerequisites", () => {
  const nodeMinimum = workspace.engines.node.replace(/^>=/, "");
  const pnpmVersion = workspace.packageManager.replace(/^pnpm@/, "");

  for (const { lang } of registry.locales) {
    test(`matches the workspace toolchain in ${lang}`, async ({
      app,
      browser,
    }) => {
      const prefix = lang === registry.sourceLang ? "" : `/${lang}`;
      await app.open(`${prefix}/guide/gateway/installation#build`);

      const prerequisites = browser.locator(".rp-doc #build + p");
      await expect(prerequisites).toContainText(`Node.js ${nodeMinimum}`);
      await expect(prerequisites).toContainText(`pnpm ${pnpmVersion}`);
    });
  }
});
