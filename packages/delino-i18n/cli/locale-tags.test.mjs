// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdtemp, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { generate, inspect, loadProject, writeJson } from "./catalog.mjs";

async function registry(t, tags) {
  const root = await mkdtemp(join(tmpdir(), "delino-locale-tags-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: ["en", ...tags].map((lang) => ({ lang, label: lang })),
  });
  return root;
}

test("registry accepts BCP 47 tags with singleton subtags as written", async (t) => {
  for (const lang of [
    "fr",
    "fr-u-ca-gregory",
    "fr-u-CA-Gregory",
    "zh-Hant-TW-u-nu-hanidec",
    "en-t-ja",
    "en-a-foo",
    "de-x-a",
  ]) {
    const root = await registry(t, [lang]);
    await writeJson(join(root, "i18n/messages/en.json"), { greeting: "Hello" });
    const project = await loadProject(root);
    assert.deepEqual(
      project.locales.map((locale) => locale.lang),
      ["en", lang],
    );
    assert.equal(await generate(project, async (_locale, input) => input), 1);
    assert.deepEqual(
      (await readdir(join(root, "i18n/messages"))).sort(),
      ["en.json", `${lang}.json`].sort(),
    );
    assert.deepEqual((await inspect(await loadProject(root))).issues, []);
  }
});

test("registry rejects invalid and unsafe tags before reading catalogs", async (t) => {
  for (const lang of [
    "",
    "fr-u",
    "x-private",
    "en-a-foo-a-bar",
    "fr-u-ca-gregory/../../secret",
    "fr\\u",
    "fr.u",
    "fr-u-ca-gregory\n",
  ]) {
    // No catalogs exist: the registry check must fail before any read.
    const root = await registry(t, [lang]);
    await assert.rejects(
      loadProject(root),
      /language (?:tag in|registry)/u,
      JSON.stringify(lang),
    );
  }
});

test("registry rejects canonically equivalent extension tags", async (t) => {
  for (const tags of [
    ["fr-u-ca-gregory", "fr-u-CA-Gregory"],
    ["en-u-ca-gregory-nu-latn", "en-u-nu-latn-ca-gregory"],
  ]) {
    const root = await registry(t, tags);
    await assert.rejects(loadProject(root), {
      message: "Invalid or duplicate language registry entry.",
    });
  }
});
