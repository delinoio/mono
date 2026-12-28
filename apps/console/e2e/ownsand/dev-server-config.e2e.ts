// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { rsbuildBin } from "../../../../packages/console-ownsand/e2e/rsbuild-bin.ts";

describe("development server configuration", () => {
  const authorityError =
    "must use an authority without @ or control characters";
  const portError = "must specify a port after the colon";
  for (const [name, value, message] of [
    ["PUBLIC_API_ORIGIN", "https://@api.invalid.test", authorityError],
    ["PUBLIC_LOGTO_ENDPOINT", "https://log\nto.invalid.test", authorityError],
    ["PUBLIC_API_ORIGIN", " https://api.invalid.test:/ ", portError],
    ["PUBLIC_LOGTO_ENDPOINT", "https://[::1]:", portError],
  ] as const) {
    test(`rejects ${JSON.stringify(value)} in ${name} before listening`, () => {
      const result = spawnSync(
        process.execPath,
        [
          rsbuildBin,
          "dev",
          "--no-env",
          "--config",
          "e2e-base.config.ts",
          "--host",
          "127.0.0.1",
          "--port",
          "0",
        ],
        {
          cwd: new URL(
            "../../../../packages/console-ownsand/",
            import.meta.url,
          ),
          env: {
            PATH: process.env.PATH,
            HOME: process.env.HOME,
            TMPDIR: process.env.TMPDIR,
            TMP: process.env.TMP,
            TEMP: process.env.TEMP,
            [name]: value,
          },
          encoding: "utf8",
          timeout: 15_000,
        },
      );

      const output = result.stdout + result.stderr;
      expect(result.status, output).toBe(1);
      expect(output).toContain(`${name} ${message}`);
      expect(output).not.toContain(value.trim());
      expect(output).not.toContain("invalid.test");
      expect(output).not.toContain("Local:");
    });
  }
});

describe("preview server configuration", () => {
  test("reports missing build output with the mock flag enabled", () => {
    const fixture = mkdtempSync(join(tmpdir(), "ownsand-preview-"));
    try {
      const result = spawnSync(
        process.execPath,
        [
          rsbuildBin,
          "preview",
          "--no-env",
          "--config",
          "e2e-base.config.ts",
          "--mode",
          "production",
          "--dist-path",
          join(fixture, "dist"),
        ],
        {
          cwd: new URL(
            "../../../../packages/console-ownsand/",
            import.meta.url,
          ),
          env: {
            PATH: process.env.PATH,
            HOME: process.env.HOME,
            TMPDIR: process.env.TMPDIR,
            TMP: process.env.TMP,
            TEMP: process.env.TEMP,
            PUBLIC_OWNSAND_MOCK_API: "true",
          },
          encoding: "utf8",
          timeout: 15_000,
        },
      );

      const output = result.stdout + result.stderr;
      expect(result.status, output).toBe(1);
      expect(output).toContain("The output directory");
      expect(output).toContain("does not exist, please build the project");
    } finally {
      rmSync(fixture, { recursive: true, force: true });
    }
  });
});
