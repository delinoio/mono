// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { describe, test } from "@e2e-dev/web";
import { rspressBin } from "./rspress-bin";

const run = promisify(execFile);
const appDirectory = fileURLToPath(new URL("..", import.meta.url));
const configPath = fileURLToPath(
  new URL("./rspress-artifact.config.ts", import.meta.url),
);
const markdownAlternate =
  /<link\b(?=[^>]*\srel="alternate")(?=[^>]*\stype="text\/markdown")[^>]*>/g;
const discoveryHint =
  /(<div\b[^>]*\sclass="rp-llms-hint"[^>]*>)([^<]*)<\/div>/g;

const contentPages = [
  { route: "index", bundleDir: "", lang: "en" },
  { route: "guide/introduction", bundleDir: "", lang: "en" },
  { route: "ko/guide/introduction", bundleDir: "ko/", lang: "ko" },
];

async function checkMarkdownDiscovery(outDir: string) {
  const notFoundHtml = await readFile(join(outDir, "404.html"), "utf8");
  assert.match(
    notFoundHtml,
    /<a\b(?=[^>]*\shref="\/")(?=[^>]*\sclass="[^"]*\brp-not-found__home-link\b)[^>]*>/,
    "404.html must retain its home link",
  );
  assert.deepEqual(notFoundHtml.match(markdownAlternate) ?? [], []);
  assert.doesNotMatch(notFoundHtml, /\brp-llms-hint\b/);
  assert.ok(!notFoundHtml.includes("/404.md"), "404.html must omit /404.md");

  for (const { route, bundleDir, lang } of contentPages) {
    const html = await readFile(join(outDir, `${route}.html`), "utf8");
    assert.match(html, new RegExp(`<html\\b[^>]*\\slang="${lang}"`));
    const alternates = (html.match(markdownAlternate) ?? []).map(
      (link) => link.match(/\shref="([^"]*)"/)?.[1],
    );
    const pageMarkdown = `${route}.md`;
    assert.deepEqual(
      alternates,
      [`/${pageMarkdown}`],
      `${route}.html must advertise its Markdown file once`,
    );

    const hints = [...html.matchAll(discoveryHint)];
    assert.equal(hints.length, 1, `${route}.html must have one discovery hint`);
    const [, hintTag, hint] = hints[0];
    assert.match(hintTag, /\saria-hidden="true"/);
    assert.match(hintTag, /\sstyle="[^"]*\bclip-path:inset\(50%\)/);
    const bundleFiles = [`${bundleDir}llms.txt`, `${bundleDir}llms-full.txt`];
    assert.deepEqual(
      hint.match(/\/[^\s,]+\.(?:md|txt)\b/g)?.sort(),
      [pageMarkdown, ...bundleFiles].map((file) => `/${file}`).sort(),
    );
    assert.match(
      await readFile(join(outDir, pageMarkdown), "utf8"),
      /^> For AI agents:/,
    );
    for (const file of bundleFiles) {
      assert.ok(
        (await readFile(join(outDir, file), "utf8")).trim(),
        `${file} must contain content`,
      );
    }
  }
}

describe("production Markdown discovery", () => {
  test("advertises Markdown on content pages and omits discovery from the 404 page", async () => {
    const outDir = await mkdtemp(join(tmpdir(), "delino-docs-artifacts-"));
    try {
      await run(
        process.execPath,
        [rspressBin(), "build", "--config", configPath],
        {
          cwd: appDirectory,
          env: { ...process.env, DELINO_DOCS_ARTIFACT_TEST_OUT_DIR: outDir },
          timeout: 60_000,
        },
      );
      await checkMarkdownDiscovery(outDir);
    } finally {
      await rm(outDir, { recursive: true, force: true });
    }
  });
});
