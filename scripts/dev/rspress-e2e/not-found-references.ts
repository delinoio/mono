// SPDX-License-Identifier: Apache-2.0
import { readFile } from "node:fs/promises";
import { join } from "node:path";

const notFoundReference = /\/404(?:\.md|\.html)?\b/;

/**
 * Returns a problem for every artifact that references a synthetic 404 page:
 * `sitemap.xml` and the `llms.txt` and `llms-full.txt` of every bundle
 * directory. `bundleDirectories` holds one directory per registered language,
 * such as `""` for the source language and `ko/`. A missing artifact rejects.
 */
export async function notFoundReferenceProblems(
  outDir: string,
  bundleDirectories: string[],
): Promise<string[]> {
  const files = [
    "sitemap.xml",
    ...bundleDirectories.flatMap((directory) => [
      `${directory}llms.txt`,
      `${directory}llms-full.txt`,
    ]),
  ];
  const problems: string[] = [];
  for (const file of files) {
    if (notFoundReference.test(await readFile(join(outDir, file), "utf8"))) {
      problems.push(`${file} must not list a 404 page`);
    }
  }
  return problems;
}
