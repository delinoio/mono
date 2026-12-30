// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, test } from "@e2e-dev/web";
import registry from "../i18n/locales.json" with { type: "json" };
import { notFoundReferenceProblems } from "../../../scripts/dev/rspress-e2e/not-found-references.ts";

const siteOrigin = "https://docs.delino.io";
const bundleDirectories = registry.locales.map(({ lang }) =>
  lang === registry.sourceLang ? "" : `${lang}/`,
);

/** Returns one valid `llms-full.txt` section, discovery line included. */
function section(url: string) {
  return `---\nurl: ${url}\n---\n\n> For AI agents: the documentation index.\n\n# Page\n`;
}

/** Returns the clean artifacts of every registered language by file name. */
function cleanArtifacts(): Map<string, string> {
  const files = new Map([
    ["sitemap.xml", `<urlset><url><loc>${siteOrigin}/</loc></url></urlset>`],
  ]);
  for (const directory of bundleDirectories) {
    const url = `${siteOrigin}/${directory}guide/introduction.md`;
    files.set(`${directory}llms.txt`, `# Delino\n\n- [Page](${url})\n`);
    files.set(`${directory}llms-full.txt`, section(url));
  }
  return files;
}

/**
 * Returns the problems of the clean artifacts after `addition` is appended to
 * `file`, or of the clean artifacts when no file is given.
 */
async function problemsWith(file?: string, addition = "") {
  const outDir = await mkdtemp(join(tmpdir(), "delino-docs-not-found-"));
  try {
    for (const directory of bundleDirectories) {
      await mkdir(join(outDir, directory), { recursive: true });
    }
    for (const [name, text] of cleanArtifacts()) {
      await writeFile(
        join(outDir, name),
        name === file ? `${text}${addition}` : text,
      );
    }
    return await notFoundReferenceProblems(outDir, bundleDirectories);
  } finally {
    await rm(outDir, { recursive: true, force: true });
  }
}

describe("synthetic 404 references", () => {
  test("accepts clean artifacts of every registered language", async () => {
    assert.ok(bundleDirectories.length > 1);
    assert.deepEqual(await problemsWith(), []);
  });

  test("rejects a 404 entry in the llms.txt of any language", async () => {
    for (const directory of bundleDirectories) {
      const file = `${directory}llms.txt`;
      const entry = `- [404](${siteOrigin}/${directory}404.md)\n`;
      assert.deepEqual(await problemsWith(file, entry), [
        `${file} must not list a 404 page`,
      ]);
    }
  });

  test("rejects a 404 section in the llms-full.txt of any language", async () => {
    for (const directory of bundleDirectories) {
      const file = `${directory}llms-full.txt`;
      const added = section(`${siteOrigin}/${directory}404.md`);
      assert.deepEqual(await problemsWith(file, added), [
        `${file} must not list a 404 page`,
      ]);
    }
  });

  test("rejects a 404 location in the sitemap", async () => {
    const location = `<url><loc>${siteOrigin}/404</loc></url>`;
    assert.deepEqual(await problemsWith("sitemap.xml", location), [
      "sitemap.xml must not list a 404 page",
    ]);
  });
});
