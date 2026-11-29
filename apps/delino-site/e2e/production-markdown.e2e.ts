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

async function checkMarkdownDiscovery(outDir: string) {
  const notFoundHtml = await readFile(join(outDir, "404.html"), "utf8");

  assert.ok(
    /<a\b(?=[^>]*\shref="\/")(?=[^>]*\sclass="[^"]*\brp-not-found__home-link\b)[^>]*>/.test(
      notFoundHtml,
    ),
    "404.html must retain its home link",
  );
  assert.deepEqual(
    {
      alternates: notFoundHtml.match(markdownAlternate) ?? [],
      advertises404Markdown: notFoundHtml
        .replace(markdownAlternate, "")
        .includes("/404.md"),
    },
    { alternates: [], advertises404Markdown: false },
    "404.html must omit Markdown discovery for the error page",
  );
  assert.doesNotMatch(notFoundHtml, /\brp-llms-hint\b/);

  for (const { lang, bundleDir } of [
    { lang: "en", bundleDir: "" },
    { lang: "ko", bundleDir: "ko/" },
  ]) {
    const route = `${bundleDir}index`;
    const html = await readFile(join(outDir, `${route}.html`), "utf8");
    assert.match(html, new RegExp(`<html\\b[^>]*\\slang="${lang}"`));

    const alternates = (html.match(markdownAlternate) ?? []).map(
      (link) => link.match(/\shref="([^"]*)"/)?.[1],
    );
    const pageMarkdown = `${route}.md`;
    assert.deepEqual(alternates, [`/${pageMarkdown}`]);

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
  test("advertises generated Markdown on the home page and omits it from the 404 page", async () => {
    // Use the production config with a separate output directory so this
    // check can run in parallel with the normal build.
    const outDir = await mkdtemp(join(tmpdir(), "delino-site-artifacts-"));
    try {
      await run(
        process.execPath,
        [rspressBin(), "build", "--config", configPath],
        {
          cwd: appDirectory,
          env: { ...process.env, DELINO_SITE_ARTIFACT_TEST_OUT_DIR: outDir },
          timeout: 60_000,
        },
      );
      await checkMarkdownDiscovery(outDir);
    } finally {
      await rm(outDir, { recursive: true, force: true });
    }
  });
});
