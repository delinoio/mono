// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { readdir, readFile } from "node:fs/promises";
import path from "node:path";
import test from "node:test";
import registry from "./i18n/locales.json" with { type: "json" };

const SUPPORT_LINK = "mailto:support@delino.io";
const GITHUB_ISSUES_URL = "github.com/delinoio/mono/issues";

const SUPPORT_PAGES = [
  "guide/introduction.md",
  "guide/getting-started.md",
  "guide/gateway/troubleshooting.md",
  "guide/ownsand/troubleshooting.md",
  "guide/sandrun/troubleshooting.md",
  "guide/sandcrew/troubleshooting.md",
  "guide/sandflow/runs.md",
  "guide/delidev.md",
  "guide/lino.md",
  "guide/byoa/troubleshooting.md",
  "guide/accounts-billing/troubleshooting.md",
];

async function listMarkdownFiles(dir) {
  const entries = await readdir(dir, { withFileTypes: true });
  const files = [];
  for (const entry of entries) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      files.push(...(await listMarkdownFiles(full)));
    } else if (entry.name.endsWith(".md")) {
      files.push(full);
    }
  }
  return files;
}

for (const { lang } of registry.locales) {
  test(`${lang} docs have no GitHub Issues links and document support@delino.io`, async () => {
    const langDir = new URL(`./docs/${lang}/`, import.meta.url).pathname;
    const allFiles = await listMarkdownFiles(langDir);
    for (const file of allFiles) {
      const content = await readFile(file, "utf8");
      assert.ok(
        !content.includes(GITHUB_ISSUES_URL),
        `${path.relative(langDir, file)} must not link to ${GITHUB_ISSUES_URL}`,
      );
    }

    for (const page of SUPPORT_PAGES) {
      const content = await readFile(path.join(langDir, page), "utf8");
      assert.ok(
        content.includes(SUPPORT_LINK),
        `${lang}/${page} must link to ${SUPPORT_LINK}`,
      );
    }
  });
}
