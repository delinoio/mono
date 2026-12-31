// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const { locales } = JSON.parse(
  await readFile(new URL("./i18n/locales.json", import.meta.url), "utf8"),
);

for (const { lang } of locales) {
  test(`Gateway usage guide names the console's label for missing values in ${lang}`, async () => {
    const [guide, catalog] = await Promise.all([
      readFile(
        new URL(`./docs/${lang}/guide/gateway/usage.md`, import.meta.url),
        "utf8",
      ),
      readFile(
        new URL(`../gateway/i18n/messages/${lang}.json`, import.meta.url),
        "utf8",
      ),
    ]);
    const label = JSON.parse(catalog)["usage.groupNotRecorded"];
    const section = guide.split("{#group}")[1]?.split("\n## ")[0];
    assert.ok(section?.includes(`**${label}**`), `Missing **${label}**`);
  });
}
