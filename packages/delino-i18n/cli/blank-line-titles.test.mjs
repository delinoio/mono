// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  generate,
  inspect,
  loadProject,
  localizeLinks,
  validateTranslation,
  writeJson,
} from "./catalog.mjs";

const localize = (text) => localizeLinks(text, "ko", "en");

test("a definition title with a blank line leaves the line as paragraph text", () => {
  for (const [open, close] of [
    ['"', '"'],
    ["'", "'"],
    ["(", ")"],
  ])
    for (const eol of ["\n", "\r\n", "\r"])
      for (const blank of ["", "  ", "\t"]) {
        const source = `[x]: /d ${open}unterminated${eol}${blank}${eol}see [a](/b) and ${close}${eol}`;
        assert.equal(localize(source), source.replace("(/b)", "(/ko/b)"));
      }
  for (const source of [
    '[x]: /d "title\n\nmore"\n',
    "[x]: /d (title\n\nmore)\n",
  ])
    assert.equal(localize(source), source);
});

test("a quote marker alone is a blank line inside a block quote title", () => {
  for (const source of [
    '> [x]: /d "a\n>\n> see [a](/b) "\n',
    '> > [x]: /d "a\n> >  \n> > see [a](/b) "\n',
    '- > [x]: /d "a\n  >\n  > see [a](/b) "\n',
  ])
    assert.equal(localize(source), source.replace("(/b)", "(/ko/b)"));
});

test("a title that only spans lines keeps its definition", () => {
  for (const source of [
    '[x]: /d "title\nmore"\n',
    "[x]: /d 'title\r\nmore'\r\n",
    "[x]: /d (title\nmore)\n",
    '[x]: /d "title\n\\"more\\""\n',
    '> [x]: /d "title\n> more"\n',
    '> [x]: /d "title\nmore"\n',
  ])
    assert.equal(localize(source), source.replace("/d", "/ko/d"));
  assert.equal(
    localize('[x]: /d "title"\n\nsee [a](/b)\n'),
    '[x]: /ko/d "title"\n\nsee [a](/ko/b)\n',
  );
});

test("a blank line after the destination drops only the later title", () => {
  const source = '[x]: /d\n"a\n\nsee [a](/b) "\n';
  assert.equal(
    localize(source),
    source.replace("/d", "/ko/d").replace("(/b)", "(/ko/b)"),
  );
});

test("an inline link title with a blank line forms no link", () => {
  assert.equal(
    localize('[a](/b "x\n\ny") and [c](/e)\n'),
    '[a](/b "x\n\ny") and [c](/ko/e)\n',
  );
  assert.equal(
    localize('[a](/b "x\ny") and [c](/e)\n'),
    '[a](/ko/b "x\ny") and [c](/ko/e)\n',
  );
});

test("validation protects a link after a title with a blank line", () => {
  const source = '[x]: /d "unterminated\n\nsee [a](/b) and "\n';
  for (const target of [
    source.replace("/b", "/CHANGED"),
    source.replace("[a](/b)", "a"),
  ])
    assert.throws(
      () => validateTranslation(source, target, true),
      /Translation changed protected links/u,
    );
});

async function project(t, registry, pages) {
  const root = await mkdtemp(join(tmpdir(), "blank-line-title-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await writeJson(join(root, "i18n/locales.json"), registry);
  await writeJson(join(root, "i18n/messages/en.json"), { shared: "Shared" });
  await mkdir(join(root, "docs/en"), { recursive: true });
  for (const [name, text] of Object.entries(pages))
    await writeFile(join(root, "docs/en", name), text);
  return root;
}

const registry = {
  sourceLang: "en",
  locales: [
    { lang: "en", label: "English" },
    { lang: "ko", label: "Korean" },
  ],
};

test("source route validation checks a link after a title with a blank line", async (t) => {
  const root = await project(
    t,
    { ...registry, sourceOnly: { pages: ["index.md"] } },
    {
      "index.md": '[x]: / "unterminated\n\nsee [a](/does-not-exist) and "\n',
    },
  );
  await assert.rejects(
    loadProject(root),
    /Unknown document route in index\.md: \/does-not-exist/u,
  );
});

test("generation localizes the link and not the paragraph text", async (t) => {
  const root = await project(t, registry, {
    "index.md": '[x]: /d "unterminated\n\nsee [a](/b) and "\n',
    "b.md": "# B\n",
    "d.md": "# D\n",
  });
  await generate(await loadProject(root), async (_locale, input) => input);
  assert.equal(
    await readFile(join(root, "docs/ko/index.md"), "utf8"),
    '[x]: /d "unterminated\n\nsee [a](/ko/b) and "\n',
  );
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});
