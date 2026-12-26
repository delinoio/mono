// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import {
  loadProject,
  localizeLinks,
  validateTranslation,
  writeJson,
} from "./catalog.mjs";

const localize = (text) => localizeLinks(text, "ko", "en");

test("a link-like attribute value keeps its text", () => {
  // In each source only the destinations that are written as `(/real)` are
  // Markdown links.
  for (const source of [
    'Read <span data-note="[Guide](/guide)">label</span> and [Guide](/real).\n',
    "Read <span data-note='[Guide](/guide)' />[Guide](/real).\n",
    'Read <span\ndata-note="[Guide](/guide)">[Guide](/real)</span>.\n',
    'Read <span data-note="\n[Guide](/guide)\n">label</span> [Guide](/real).\n',
    '> Read <span\n> data-note="[Guide](/guide)">[Guide](/real)</span>.\n',
    '- Read <span\n  data-note="![Logo](/logo)">[Guide](/real)</span>.\n',
    '## <span title="[Guide](/guide)">[Guide](/real)</span>\n',
    '| <span title="[Guide](/guide)">a</span> | [Guide](/real) |\n| --- | --- |\n',
    '[<span title="](/guide)">label</span>](/real)\n',
  ])
    assert.equal(localize(source), source.replace("(/real)", "(/ko/real)"));
});

test("text that is not an inline tag keeps its links", () => {
  for (const source of [
    // An escaped `<` and an unclosed tag are prose.
    '\\<span data-note="[Guide](/real)">\n',
    'a <span data-note="[Guide](/real)"\n',
    'a <span data-note="\n\n[Guide](/real)">\n',
    // Inside a link destination or title, `<` starts no tag.
    "[a](</b> \"<c d='\") [Guide](/real) '>\n",
    "a < b [Guide](/real) > c\n",
  ])
    assert.ok(localize(source).includes("(/ko/real)"), source);
});

test("a translation can change a link-like attribute value", () => {
  const source =
    '<span title="[Guide](/guide) [x][x]">[Guide](/guide)</span>\n\n[x]: /x\n';
  validateTranslation(
    source,
    '<span title="안내">[안내](/guide)</span>\n\n[x]: /x\n',
    true,
  );
  assert.throws(
    () =>
      validateTranslation(
        source,
        '<span title="[Guide](/guide) [x][x]">안내</span>\n\n[x]: /x\n',
        true,
      ),
    /protected links/u,
  );
});

async function fixture(t, page) {
  const root = await mkdtemp(join(tmpdir(), "inline-html-attribute-links-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [{ lang: "en", label: "English" }],
    sourceOnly: {},
  });
  await writeJson(join(root, "i18n/messages/en.json"), { shared: "Shared" });
  await mkdir(dirname(join(root, "docs/en/index.md")), { recursive: true });
  await writeFile(join(root, "docs/en/index.md"), page);
  return root;
}

test("the source-only route check skips attribute values", async (t) => {
  await loadProject(
    await fixture(t, 'Read <span data-note="[x](/missing)">label</span>.\n'),
  );
  await assert.rejects(
    loadProject(
      await fixture(t, 'Read <span data-note="x">[x](/missing)</span>.\n'),
    ),
    { message: "Unknown document route in index.md: /missing" },
  );
});
