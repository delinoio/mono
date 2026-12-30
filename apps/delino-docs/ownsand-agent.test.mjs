// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

for (const { lang } of registry.locales) {
  test(`${lang} lists the public OwnSand agent service commands`, async () => {
    const page = await readFile(
      new URL(`./docs/${lang}/guide/ownsand/agent.md`, import.meta.url),
      "utf8",
    );
    const commands = Array.from(
      page.matchAll(/^\|\s*`ownsand-agent service ([^`]+)`\s*\|/gm),
      (match) => match[1],
    );
    assert.deepEqual(commands.sort(), ["install", "print"]);
  });
}
