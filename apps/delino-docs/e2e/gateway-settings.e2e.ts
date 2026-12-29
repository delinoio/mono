// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import locales from "../i18n/locales.json" with { type: "json" };

describe("gateway settings reference", () => {
  for (const { lang } of locales.locales) {
    test(`documents the trusted proxy setting on ${lang}`, async ({
      app,
      screen,
    }) => {
      const prefix = lang === locales.sourceLang ? "" : `/${lang}`;
      await app.open(`${prefix}/guide/gateway/settings`);

      const row = screen.getByRole("row", { name: /^TRUSTED_PROXY / });
      await expect(row).toContainText("false");
      await expect(row).toContainText("X-Forwarded-For");
      await expect(row.getByRole("link")).toHaveAttribute(
        "href",
        `${prefix}/guide/gateway/deployment#tls`,
      );
    });

    test(`documents the managed video links and origin on ${lang}`, async ({
      app,
      screen,
    }) => {
      const prefix = lang === locales.sourceLang ? "" : `/${lang}`;
      await app.open(`${prefix}/guide/gateway/settings`);

      const row = screen.getByRole("row", { name: /^PUBLIC_ORIGIN / });
      await expect(row).toContainText("polling_url");
      await expect(row).toContainText(/\burls\b/);
      await expect(row).toContainText("unsigned_urls");
      await expect(row).toContainText("/api/v1/videos/<id>");
      await expect(row).toContainText("localhost");
      await expect(row).toContainText("0.7.2");
    });
  }
});
