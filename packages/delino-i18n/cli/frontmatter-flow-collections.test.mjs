// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import yaml from "js-yaml";
import { loadProject, localizeLinks, writeJson } from "./catalog.mjs";

const page = (frontmatter) => `---\n${frontmatter}\n---\nBody\n`;
const localize = (frontmatter) => localizeLinks(page(frontmatter), "ko", "en");

test("a block scalar stays prose after a closed flow collection", () => {
  for (const collection of [
    "tags: [a ]",
    "tags: [a]",
    "tags: ['a']",
    'tags: ["a"]',
    "tags: [[a]]",
    "theme: {a: x}",
    'data: {"a":"]"}',
    'data: {"a":[x],"b":{c: d}}',
    "data: {a: x, # ]\n  b: y}",
    "data:\n  [a, b]",
    "? [a]\n: [b]",
    // Brackets in a plain scalar open no collection.
    "title: see [x]",
    "title: see [ x",
    "title: a {b",
  ])
    for (const header of ["|", ">", "|-", ">+", "|2"]) {
      const frontmatter = `${collection}\ndescription: ${header}\n  link: /inner`;
      assert.equal(localize(frontmatter), page(frontmatter), frontmatter);
    }
  const sequence = "- [a]\n- |-\n  link: /inner";
  assert.equal(localize(sequence), page(sequence));
});

test("real link fields around the scalar are still localized", () => {
  for (const [before, after] of [
    ["hero: {theme: brand, text: Start, link: /guide}", ""],
    ["hero: {link: '/guide'}", ""],
    ['hero: {"link":"/guide,"}', ""],
    ['hero: {link: "/guide "}', ""],
    ["tags: [a]", "\nhero:\n  link: /guide"],
    ["actions: [{text: a, link: /guide}]", ""],
    ["hero: {link: {link: /guide}}", ""],
    ["link: [{link: /guide}]", ""],
  ]) {
    const frontmatter = `${before}\ndescription: |\n  link: /inner${after}`;
    const output = localize(frontmatter);
    assert.equal(
      output,
      page(frontmatter).replace("/guide", "/ko/guide"),
      frontmatter,
    );
    // The rewrite keeps the document valid and the scalar unchanged.
    assert.equal(
      yaml.load(output.split("---\n")[1]).description,
      yaml.load(frontmatter).description,
    );
  }
});

async function fixture(t, frontmatter) {
  const root = await mkdtemp(join(tmpdir(), "frontmatter-flow-collections-"));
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

test("the source-only route check skips the scalar only", async (t) => {
  for (const collection of ["tags: [a]", "tags: ['a']", "theme: {a: x}"]) {
    await loadProject(
      await fixture(t, `${collection}\ndescription: |\n  link: /inner`),
    );
    await assert.rejects(
      loadProject(await fixture(t, `${collection}\nlink: /inner`)),
      { message: "Unknown document route in index.md: /inner" },
    );
  }
});
