// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

for (const { lang } of registry.locales) {
  test(`${lang} directs Codex sign-in files only to personal settings`, async () => {
    const page = await readFile(
      new URL(`./docs/${lang}/guide/sandcrew/secrets.md`, import.meta.url),
      "utf8",
    );
    const guidance = page
      .split(/\r?\n\r?\n/u)
      .find(
        (paragraph) =>
          !paragraph.startsWith("-") &&
          paragraph.includes("OpenAI Codex") &&
          paragraph.includes("`auth.json`"),
      );
    assert.ok(guidance, "Missing Codex credential scope guidance");
    assert.match(guidance, /API/u);
    // Only the personal settings link belongs in the sign-in instructions.
    const settings = guidance.match(/\*\*[^*]+\*\*/gu);
    assert.equal(settings?.length, 1);
    assert.ok(page.includes(`→ ${settings[0]}`));
  });
}
