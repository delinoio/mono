// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { loadProject, localizeLinks, writeJson } from "./catalog.mjs";

const localize = (text) => localizeLinks(text, "ko", "en");

// Each spelling is the absolute destination `/guide` for a renderer, with the
// written text that the localized document keeps after the prefix.
const spellings = [
  "\\/guide",
  "&#47;guide",
  "&#x2F;guide",
  "&sol;guide",
  "<\\/guide>",
];

const prefixed = (spelling) =>
  spelling.startsWith("<") ? `</ko${spelling.slice(1)}` : `/ko${spelling}`;

test("an escaped leading slash localizes like a literal one", () => {
  for (const spelling of spellings) {
    assert.equal(
      localize(`[Guide](${spelling})\n`),
      `[Guide](${prefixed(spelling)})\n`,
    );
    assert.equal(
      localize(`[Guide][ref]\n\n[ref]: ${spelling} "Title"\n`),
      `[Guide][ref]\n\n[ref]: ${prefixed(spelling)} "Title"\n`,
    );
  }
});

test("images, external links and localized routes keep their paths", () => {
  for (const source of [
    "![Logo](\\/logo.svg)\n",
    "![Logo][logo]\n\n[logo]: &#47;logo.svg\n",
    "[Host](\\//example.test)\n",
    "[Host](/&#47;example.test)\n",
    "[Host](/\\/example.test)\n",
    "[Relative](%2Fguide)\n",
    "[Site](https:\\//example.test/)\n",
  ])
    assert.equal(localize(source), source);
  const source = "[Guide](\\/ko/guide)\n";
  assert.equal(
    localizeLinks(source, "ko", "en", new Set(["/ko/guide"])),
    source,
  );
});

async function fixture(t, page) {
  const root = await mkdtemp(join(tmpdir(), "escaped-link-destinations-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [{ lang: "en", label: "English" }],
    sourceOnly: {},
  });
  await writeJson(join(root, "i18n/messages/en.json"), { shared: "Shared" });
  for (const [path, text] of [
    ["docs/en/index.md", page],
    ["docs/en/guide.md", "# Guide\n"],
  ]) {
    await mkdir(dirname(join(root, path)), { recursive: true });
    await writeFile(join(root, path), text);
  }
  return root;
}

test("the source-only route check reads an escaped leading slash", async (t) => {
  for (const spelling of spellings) {
    const unknown = spelling.replace("guide", "missing");
    for (const page of [
      `[Missing](${unknown})\n`,
      `[Missing][ref]\n\n[ref]: ${unknown}\n`,
    ])
      await assert.rejects(loadProject(await fixture(t, page)), {
        message: /^Unknown document route in index\.md: /u,
      });
    await loadProject(await fixture(t, `[Guide](${spelling})\n`));
  }
  // `/&#47;missing` is the protocol-relative URL `//missing`.
  await loadProject(await fixture(t, "[Host](/&#47;missing)\n"));
});
