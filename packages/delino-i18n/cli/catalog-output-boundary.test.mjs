// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
  lstat,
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
import { generate, loadProject, writeJson } from "./catalog.mjs";

async function fixture(t) {
  const base = await mkdtemp(join(tmpdir(), "catalog-output-boundary-"));
  t.after(() => rm(base, { recursive: true, force: true }));
  const root = join(base, "app");
  const external = join(base, "external");
  await mkdir(external);
  await writeJson(join(root, "i18n/locales.json"), {
    sourceLang: "en",
    locales: [
      { lang: "en", label: "English" },
      { lang: "ko", label: "Korean" },
    ],
  });
  return { root, external };
}

const source = async (directory) =>
  writeJson(join(directory, "en.json"), { shared: "Shared" });

// A junction needs no privilege on Windows; other platforms ignore the type.
const link = (target, path) => symlink(target, path, "junction");

const echo = async (_locale, input) => input;
const translated = async (path) => JSON.parse(await readFile(path, "utf8"));

test("a linked catalog directory outside the app receives nothing", async (t) => {
  for (const existing of [undefined, '{"shared":"keep"}\n']) {
    const { root, external } = await fixture(t);
    await source(external);
    if (existing) await writeFile(join(external, "ko.json"), existing);
    await link(external, join(root, "i18n/messages"));
    let requests = 0;
    await assert.rejects(
      generate(await loadProject(root), async (_locale, input) => {
        requests++;
        return input;
      }),
      /Generated message catalog directory .* resolves outside the app/u,
    );
    assert.equal(requests, 0);
    assert.deepEqual(
      (await readdir(external)).sort(),
      existing ? ["en.json", "ko.json"] : ["en.json"],
    );
    if (existing)
      assert.equal(await readFile(join(external, "ko.json"), "utf8"), existing);
    await assert.rejects(lstat(join(root, "i18n/state.json")), {
      code: "ENOENT",
    });
  }
});

test("catalog directories inside the app receive translations", async (t) => {
  for (const linked of [false, true]) {
    const { root } = await fixture(t);
    const directory = join(root, linked ? "catalogs" : "i18n/messages");
    await source(directory);
    if (linked) await link(directory, join(root, "i18n/messages"));
    assert.equal(await generate(await loadProject(root), echo), 1);
    assert.deepEqual(await translated(join(directory, "ko.json")), {
      shared: "Shared",
    });
  }
});
