// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

for (const { lang } of registry.locales) {
  test(`${lang} directs OwnSand users to the shared billing action`, async () => {
    const page = (path) =>
      readFile(
        new URL(`./docs/${lang}/guide/${path}.md`, import.meta.url),
        "utf8",
      );
    const billing = await page("accounts-billing");
    const step = billing
      .split("\n")
      .find(
        (line) =>
          /^\d+\. /.test(line) &&
          ["OwnSand", "SandRun", "SandFlow", "Gateway Cloud"].every((service) =>
            line.includes(service),
          ),
      );
    assert.ok(step, "One step links all four services");
    const action = step.match(/\*\*[^*]+\*\*/g)?.at(-1);
    assert.ok(action);
    const quickstart = await page("ownsand/quickstart");
    assert.ok(
      quickstart
        .split("\n")
        .some(
          (line) => line.includes("Delino Accounts") && line.includes(action),
        ),
    );
  });
}
