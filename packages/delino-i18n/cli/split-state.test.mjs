// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
  access,
  mkdir,
  mkdtemp,
  readFile,
  readdir,
  rm,
  symlink,
  writeFile,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  fingerprint,
  generate,
  inspect,
  loadProject,
  writeJson,
} from "./catalog.mjs";

const greeting = "Hello";
const identity = async (_locale, input) => input;

async function project(t, languages = ["ko", "ja"]) {
  const root = await mkdtemp(join(tmpdir(), "delino-split-state-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: ["en", ...languages].map((lang) => ({ lang, label: lang })),
  });
  await writeJson(join(root, "i18n/messages/en.json"), { greeting });
  for (const lang of languages) {
    await writeJson(join(root, `i18n/messages/${lang}.json`), { greeting });
    await writeJson(join(root, `i18n/state/${lang}.json`), {
      "messages/greeting": fingerprint(greeting),
    });
  }
  return root;
}

test("a state directory holds one file per language", async (t) => {
  const root = await project(t);
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);

  const other = await readFile(join(root, "i18n/state/ja.json"), "utf8");
  await writeJson(join(root, "i18n/messages/en.json"), {
    greeting,
    added: "New source",
  });
  assert.equal(await generate(await loadProject(root), identity, "ko"), 1);
  assert.deepEqual(
    JSON.parse(await readFile(join(root, "i18n/state/ko.json"), "utf8")),
    {
      "messages/greeting": fingerprint(greeting),
      "messages/added": fingerprint("New source"),
    },
  );
  assert.equal(await readFile(join(root, "i18n/state/ja.json"), "utf8"), other);
  await assert.rejects(access(join(root, "i18n/state.json")), {
    code: "ENOENT",
  });
  assert.equal(await generate(await loadProject(root), identity), 1);
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("an empty state directory selects one file per language", async (t) => {
  const root = await project(t);
  await rm(join(root, "i18n/state"), { recursive: true });
  await mkdir(join(root, "i18n/state"));
  await generate(await loadProject(root), identity);
  assert.deepEqual((await readdir(join(root, "i18n/state"))).sort(), [
    "ja.json",
    "ko.json",
  ]);
});

test("the state of a removed locale requires explicit cleanup", async (t) => {
  const root = await project(t);
  const registry = JSON.parse(
    await readFile(join(root, "i18n/locales.json"), "utf8"),
  );
  registry.locales.pop();
  await writeJson(join(root, "i18n/locales.json"), registry);
  assert.deepEqual((await inspect(await loadProject(root))).issues, [
    "ja: obsolete translation state in i18n/state/ja.json. Remove this file explicitly.",
  ]);
  await rm(join(root, "i18n/state/ja.json"));
  assert.deepEqual((await inspect(await loadProject(root))).issues, []);
});

test("an app keeps its state in one layout", async (t) => {
  const root = await project(t);
  await writeJson(join(root, "i18n/state.json"), {});
  await assert.rejects(loadProject(root), /not in both/u);
});

test("the state directory accepts only state files", async (t) => {
  const root = await project(t);
  const directory = join(root, "i18n/state");
  // An interrupted write leaves a temporary file.
  await writeFile(join(directory, "ko.json.b2b1.tmp"), "{");
  await loadProject(root);

  await writeFile(join(directory, "notes.txt"), "");
  await assert.rejects(
    loadProject(root),
    /Unexpected file in i18n\/state\/: notes\.txt/u,
  );
  await rm(join(directory, "notes.txt"));

  for (const invalid of [[], { "messages/greeting": 1 }]) {
    await writeJson(join(directory, "ko.json"), invalid);
    await assert.rejects(loadProject(root), /ko.* must be a /u);
  }
  await rm(join(directory, "ko.json"));
  await symlink(join(directory, "ja.json"), join(directory, "ko.json"));
  await assert.rejects(loadProject(root), /symbolic links/u);
});
