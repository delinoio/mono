// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

for (const { lang } of registry.locales) {
  for (const product of ["ownsand", "sandrun"]) {
    test(`${lang} ${product} CLI lists organizations without team administration commands`, async () => {
      const page = await readFile(
        new URL(`./docs/${lang}/guide/${product}/cli.md`, import.meta.url),
        "utf8",
      );
      assert.match(page, /`(?:delino ownsand )?org list`/);
      assert.doesNotMatch(
        page,
        /`(?:delino (?:ownsand|sandrun) )?(?:member|org (?:create|delete|transfer))\b/,
      );
    });
  }
}
