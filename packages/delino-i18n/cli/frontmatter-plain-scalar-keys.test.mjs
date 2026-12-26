// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { loadProject, localizeLinks, writeJson } from "./catalog.mjs";

const page = (frontmatter) => `---\n${frontmatter}\n---\nBody\n`;
const localize = (frontmatter) => localizeLinks(page(frontmatter), "ko", "en");

test("a link-like key inside a plain scalar stays prose", () => {
  for (const prose of [
    'description: This is prose\n  "link":/guide',
    "description: This is prose\n  'link':/guide",
    'description: see "link":/guide here',
    'data: {description: prose "link":/guide}',
    'data: {description: prose\n  "link":/guide}',
    'data: [prose "link":/guide]',
  ]) {
    const frontmatter = `${prose}\nhero:\n  link: /guide`;
    assert.equal(
      localize(frontmatter),
      page(frontmatter).replace("  link: /guide", "  link: /ko/guide"),
      prose,
    );
  }
});

test("a quoted key in a flow collection needs no space", () => {
  for (const frontmatter of [
    'hero: {"link":/guide}',
    "hero: {'link':/guide}",
    'hero: {text: a, "link":/guide}',
    'hero: {text: a,"link":"/guide"}',
    'hero: {text: a, # note\n  "link":/guide}',
    'actions: [{"link":/guide}]',
    '{"link":/guide}',
  ])
    assert.equal(
      localize(frontmatter),
      page(frontmatter).replace("/guide", "/ko/guide"),
      frontmatter,
    );
});

async function fixture(t, frontmatter) {
  const root = await mkdtemp(join(tmpdir(), "frontmatter-plain-scalar-keys-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [{ lang: "en", label: "English" }],
    sourceOnly: {},
  });
  await writeJson(join(root, "i18n/messages/en.json"), { shared: "Shared" });
  await mkdir(dirname(join(root, "docs/en/index.md")), { recursive: true });
  await writeFile(join(root, "docs/en/index.md"), page(frontmatter));
  return root;
}

test("the source-only route check reads real fields only", async (t) => {
  await loadProject(
    await fixture(
      t,
      'description: This is prose\n  "link":/missing\nhero:\n  link: /',
    ),
  );
  await assert.rejects(loadProject(await fixture(t, "link: /missing")), {
    message: "Unknown document route in index.md: /missing",
  });
});
