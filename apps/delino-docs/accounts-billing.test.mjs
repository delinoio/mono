// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

for (const { lang } of registry.locales) {
  test(`${lang} names Paddle for checkout, payment method changes and invoices`, async () => {
    const page = await readFile(
      new URL(
        `./docs/${lang}/guide/accounts-billing/credit.md`,
        import.meta.url,
      ),
      "utf8",
    );
    for (const anchor of ["start", "payment-method", "invoices"]) {
      const section = page.split(`{#${anchor}}`)[1]?.split("\n## ")[0];
      assert.ok(section?.includes("Paddle"), `Missing Paddle in #${anchor}`);
    }
  });
}
