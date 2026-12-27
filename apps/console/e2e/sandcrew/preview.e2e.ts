// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("preview", () => {
  test("reports the missing build even with invalid build settings", () => {
    const manifestPath = createRequire(import.meta.url).resolve(
      "@rsbuild/core/package.json",
    );
    const { bin } = JSON.parse(readFileSync(manifestPath, "utf8")) as {
      bin: { rsbuild: string };
    };
    const rsbuildBin = resolve(dirname(manifestPath), bin.rsbuild);
    const directory = mkdtempSync(join(tmpdir(), "sandcrew-preview-"));
    try {
      const result = spawnSync(
        process.execPath,
        [
          rsbuildBin,
          "preview",
          "--no-env",
          "--config",
          "e2e-base.config.ts",
          "--dist-path",
          join(directory, "dist"),
        ],
        {
          cwd: new URL(
            "../../../../packages/console-sandcrew/",
            import.meta.url,
          ),
          env: {
            PATH: process.env.PATH,
            HOME: process.env.HOME,
            TMPDIR: process.env.TMPDIR,
            TMP: process.env.TMP,
            TEMP: process.env.TEMP,
            PUBLIC_SANDCREW_MOCK_API: "true",
          },
          encoding: "utf8",
          timeout: 30_000,
        },
      );
      expect(result.error).toBeUndefined();
      expect(result.status).toBe(1);
      expect(result.stderr).toContain(
        "please build the project before previewing",
      );
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  });
});
