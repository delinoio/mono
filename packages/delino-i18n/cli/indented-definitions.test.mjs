// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  generate,
  loadProject,
  localizeLinks,
  validateTranslation,
  writeJson,
} from "./catalog.mjs";

const localize = (input) => localizeLinks(input, "ko", "en");

// A definition that follows another one continues its paragraph, so the parser
// drops all of its indentation.
const continuations = [
  "[x]: /one\n    [b]: /two\n",
  "[x]: /one\n\t[b]: /two\n",
  "[x]: /one\n     [b]: /two\n",
  "[x]: /one\n[y]: /three\n     [b]: /two\n",
  '[x]: /one "title"\r\n  \t[b]: /two "title"\r\n',
  "[x]: /one\n    [b]:\n    /two\n",
  "> [x]: /one\n>     [b]: /two\n",
  "> [x]: /one\n    [b]: /two\n",
  "- [x]: /one\n      [b]: /two\n",
  "> - [x]: /one\n>   \t[b]: /two\n",
];

test("indented definitions that continue a definition paragraph are localized and protected", () => {
  for (const definitions of continuations) {
    const source = `[Read][b]\n\n${definitions}`;
    assert.equal(
      localize(source),
      source
        .replace("/one", "/ko/one")
        .replace("/three", "/ko/three")
        .replace("/two", "/ko/two"),
      JSON.stringify(source),
    );
    assert.throws(
      () => validateTranslation(source, source.replace("/two", "/other"), true),
      /changed protected links/u,
      JSON.stringify(source),
    );
  }
});

test("indented lines that are paragraph text stay unprotected prose", () => {
  for (const source of [
    "text\n    [b]: /two\n",
    "[x]: <x> trailing\n    [b]: /two\n",
    "[x]: <x>\ntext\n    [b]: /two\n",
    "# Heading\ntext\n\t[b]: /two\n",
  ]) {
    assert.equal(localize(source), source, JSON.stringify(source));
    validateTranslation(source, source.replace("/two", "/other"), true);
  }
});

test("indented lines that start a block stay indented code", () => {
  for (const source of [
    "    [b]: /two\n",
    "[x]: <x>\n\n    [b]: /two\n",
    "# Heading\n    [b]: /two\n",
    "- [x]: <x>\n\n      [b]: /two\n",
    "```\n[x]: <x>\n    [b]: /two\n```\n",
  ]) {
    assert.equal(localize(source), source, JSON.stringify(source));
    assert.throws(
      () => validateTranslation(source, source.replace("/two", "/other"), true),
      /changed protected code blocks/u,
      JSON.stringify(source),
    );
  }
});

async function project(t, page) {
  const root = await mkdtemp(join(tmpdir(), "indented-definitions-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
    sourceOnly: {},
  });
  await writeJson(join(root, "i18n/messages/en.json"), { home: "Home" });
  await mkdir(join(root, "docs/en"), { recursive: true });
  await writeFile(join(root, "docs/en/index.md"), page);
  return root;
}

test("source route validation reads an indented continuation definition", async (t) => {
  const root = await project(t, "# Home\n\n[x]: /\n    [b]: /does-not-exist\n");
  await assert.rejects(
    loadProject(root),
    /Unknown document route in index\.md: \/does-not-exist/u,
  );
});

test("generation localizes an indented continuation definition", async (t) => {
  const root = await project(t, "# Home\n\n[Read][b]\n\n[x]: /\n\t[b]: /\n");
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(
    await readFile(join(root, "docs/ko/index.md"), "utf8"),
    "# Home\n\n[Read][b]\n\n[x]: /ko/\n\t[b]: /ko/\n",
  );
});
