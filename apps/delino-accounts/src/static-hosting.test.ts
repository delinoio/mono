// SPDX-License-Identifier: Apache-2.0
import { existsSync, readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

// Cloudflare Pages serves the single-page-application fallback only while the
// build output has no top-level `404.html`, and it ignores a `_redirects`
// rule that rewrites to `/index.html` (a splat or a literal path) as an
// infinite loop. These tests guard the build input (`public/`, which Rsbuild
// copies to the output root).
const publicDirectory = new URL("../public/", import.meta.url);

/**
 * Returns true when a `_redirects` line rewrites (status 200) a source, literal
 * or splat, to the index document. Pages reads `source destination [status]`
 * and defaults the status to 302, so a rule without a status is a redirect.
 */
function isRewriteToIndexRule(line: string): boolean {
  const [source, destination, status] = line.trim().split(/\s+/);
  if (source === undefined || destination === undefined) {
    return false;
  }
  return /^\/index(\.html)?$/.test(destination) && status === "200";
}

describe("Cloudflare Pages static hosting input", () => {
  test("does not ship a top-level 404.html that disables the SPA fallback", () => {
    expect(existsSync(new URL("404.html", publicDirectory))).toBe(false);
  });

  test("does not ship a _redirects rule that rewrites to the index document", () => {
    const redirectsUrl = new URL("_redirects", publicDirectory);
    if (!existsSync(redirectsUrl)) {
      return;
    }
    const rules = readFileSync(redirectsUrl, "utf8")
      .split("\n")
      .filter((line) => line.trim() !== "" && !line.trim().startsWith("#"));
    expect(rules.filter(isRewriteToIndexRule)).toEqual([]);
  });

  test("detects rewrites to the index document", () => {
    expect(isRewriteToIndexRule("/* /index.html 200")).toBe(true);
    expect(isRewriteToIndexRule("/app/* /index 200")).toBe(true);
    expect(isRewriteToIndexRule("/account /index.html 200")).toBe(true);
    expect(isRewriteToIndexRule("  /account\t/index.html  200  ")).toBe(true);
    expect(isRewriteToIndexRule("/account /index.html 301")).toBe(false);
    expect(isRewriteToIndexRule("/account /index.html")).toBe(false);
    expect(isRewriteToIndexRule("/* /app.html 200")).toBe(false);
    expect(isRewriteToIndexRule("/account /accounts/index.html 200")).toBe(
      false,
    );
    expect(isRewriteToIndexRule("/account")).toBe(false);
  });
});
