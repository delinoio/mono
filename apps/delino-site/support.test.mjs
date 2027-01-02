// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

const SUPPORT_LINK = "mailto:support@delino.io";
const SUPPORT_PAGES = ["about.md", "privacy.md", "developers.md", "lino.md"];

for (const { lang } of registry.locales) {
  test(`${lang} pages document support@delino.io`, async () => {
    for (const file of SUPPORT_PAGES) {
      const page = await readFile(
        new URL(`./docs/${lang}/${file}`, import.meta.url),
        "utf8",
      );
      assert.ok(
        page.includes(SUPPORT_LINK),
        `${lang}/${file} must link to ${SUPPORT_LINK}`,
      );
    }
  });

  test(`${lang} catalog defines footer.support`, async () => {
    const messages = JSON.parse(
      await readFile(
        new URL(`./i18n/messages/${lang}.json`, import.meta.url),
        "utf8",
      ),
    );
    assert.equal(typeof messages["footer.support"], "string");
    assert.ok(messages["footer.support"].trim().length > 0);
  });
}

test("site footer and home markdown include the support email link", async () => {
  const [sections, themeIndex] = await Promise.all([
    readFile(new URL("./theme/site-sections.tsx", import.meta.url), "utf8"),
    readFile(new URL("./theme/index.tsx", import.meta.url), "utf8"),
  ]);
  assert.ok(sections.includes(SUPPORT_LINK));
  assert.ok(sections.includes('t("footer.support")'));
  assert.ok(themeIndex.includes(SUPPORT_LINK));
  assert.ok(themeIndex.includes('t("footer.support")'));
});
