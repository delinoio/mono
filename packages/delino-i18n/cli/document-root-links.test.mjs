// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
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
import { generate, inspect, loadProject, writeJson } from "./catalog.mjs";

const page = "# Page\n\nText.\n";
const linkedInput = /^Translation inputs must not be symbolic links\.$/u;

async function fixture(t) {
  const base = await mkdtemp(join(tmpdir(), "document-root-links-"));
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
  await writeJson(join(root, "i18n/messages/en.json"), { shared: "Shared" });
  return { root, external };
}

async function writePage(directory) {
  await mkdir(join(directory, "guide"), { recursive: true });
  await writeFile(join(directory, "guide/page.md"), page);
}

// A junction needs no privilege on Windows; other platforms ignore the type.
const link = (target, path) => symlink(target, path, "junction");

const echo = async (_locale, input) => input;

const listing = async (directory) =>
  (await readdir(directory, { recursive: true })).sort();

test("a linked source documentation root is rejected", async (t) => {
  const { root, external } = await fixture(t);
  await writePage(external);
  await mkdir(join(root, "docs"));
  await link(external, join(root, "docs/en"));
  await assert.rejects(loadProject(root), { message: linkedInput });
});

test("a missing source documentation root has no pages", async (t) => {
  const { root } = await fixture(t);
  const project = await loadProject(root);
  assert.deepEqual(
    project.units.map((unit) => unit.id),
    ["messages/shared"],
  );
});

test("a linked target locale root receives no generated page", async (t) => {
  const { root, external } = await fixture(t);
  await writePage(join(root, "docs/en"));
  await writeFile(join(external, "keep.txt"), "keep");
  await link(external, join(root, "docs/ko"));
  const project = await loadProject(root);
  await assert.rejects(inspect(project), { message: linkedInput });
  await assert.rejects(
    generate(project, async () => assert.fail("no request is expected")),
    { message: linkedInput },
  );
  assert.deepEqual(await listing(external), ["keep.txt"]);
});

test("a linked documentation directory cannot take pages out of the app", async (t) => {
  const { root, external } = await fixture(t);
  await writePage(join(external, "en"));
  await link(external, join(root, "docs"));
  const before = await listing(external);
  await assert.rejects(
    generate(await loadProject(root), async () =>
      assert.fail("no request is expected"),
    ),
    /resolves outside the app/u,
  );
  assert.deepEqual(await listing(external), before);
  await assert.rejects(readFile(join(root, "i18n/messages/ko.json")), {
    code: "ENOENT",
  });
});

test("a documentation directory linked inside the app still generates", async (t) => {
  const { root } = await fixture(t);
  await writePage(join(root, "content/en"));
  await link(join(root, "content"), join(root, "docs"));
  assert.equal(await generate(await loadProject(root), echo), 2);
  assert.equal(
    await readFile(join(root, "content/ko/guide/page.md"), "utf8"),
    page,
  );
});

test("missing and existing locale directories still generate", async (t) => {
  for (const existing of [false, true]) {
    const { root } = await fixture(t);
    await writePage(join(root, "docs/en"));
    if (existing) await mkdir(join(root, "docs/ko"));
    assert.equal(await generate(await loadProject(root), echo), 2);
    assert.equal(
      await readFile(join(root, "docs/ko/guide/page.md"), "utf8"),
      page,
    );
  }
});
