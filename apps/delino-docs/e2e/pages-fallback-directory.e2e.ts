// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, test } from "@e2e-dev/web";
import { resolvePagesRequest } from "../../../scripts/dev/rspress-e2e/pages-fallback.ts";

describe("Pages fallback of a directory URL", () => {
  test("serves the closest 404.html of the requested directory", async () => {
    const outDir = await mkdtemp(join(tmpdir(), "delino-docs-fallback-"));
    const nestedNotFound = join(outDir, "nested", "404.html");
    const nestedIndex = join(outDir, "nested", "index.html");
    const rootNotFound = join(outDir, "404.html");

    /** Checks the status and the served file of each URL path. */
    async function assertAnswers(
      urlPaths: string[],
      status: number,
      file: string,
    ) {
      for (const urlPath of urlPaths) {
        const answer = await resolvePagesRequest(outDir, urlPath);
        assert.equal(answer?.status, status, urlPath);
        assert.equal(answer?.file, file, urlPath);
      }
    }

    try {
      await mkdir(join(outDir, "nested"));
      await writeFile(rootNotFound, "root");
      await writeFile(nestedNotFound, "nested");

      await assertAnswers(
        ["/nested/", "/nested/?page=2", "/nested/missing", "/nested/deep/"],
        404,
        nestedNotFound,
      );
      await assertAnswers(["/", "/?page=2", "/missing/"], 404, rootNotFound);

      // Without the nested file, the search continues in the ancestors.
      await rm(nestedNotFound);
      await assertAnswers(["/nested/", "/nested/missing"], 404, rootNotFound);

      await writeFile(nestedIndex, "index");
      await assertAnswers(["/nested/"], 200, nestedIndex);

      // Without any fallback, the helper has no answer.
      await rm(nestedIndex);
      await rm(rootNotFound);
      for (const urlPath of ["/", "/nested/", "/nested/missing"]) {
        assert.equal(
          (await resolvePagesRequest(outDir, urlPath)) ?? "none",
          "none",
          urlPath,
        );
      }
    } finally {
      await rm(outDir, { recursive: true, force: true });
    }
  });
});
