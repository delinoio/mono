// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

for (const { lang } of registry.locales) {
  test(`${lang} identifies the payment processor in the Accounts privacy disclosure`, async () => {
    const page = await readFile(
      new URL(`./docs/${lang}/privacy.md`, import.meta.url),
      "utf8",
    );
    const billing = page
      .split("\n")
      .find(
        (line) =>
          line.includes("https://accounts.delino.io") &&
          line.includes("Paddle"),
      );
    assert.ok(
      billing,
      "The billing disclosure must name Paddle alongside Delino Accounts",
    );
  });
}
