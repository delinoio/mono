// SPDX-License-Identifier: Apache-2.0
import { createRsbuild, loadConfig, mergeRsbuildConfig } from "@rsbuild/core";
import { expect, test } from "@rstest/core";
import { mkdtemp, readFile, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

test("the production bundle includes styles and SDK code for iOS 15.0", async () => {
  const dist = await mkdtemp(join(tmpdir(), "lino-webview-"));
  try {
    const { content } = await loadConfig({ command: "build" });
    const builder = await createRsbuild({
      rsbuildConfig: mergeRsbuildConfig(content, {
        mode: "production",
        output: { cleanDistPath: false, distPath: { root: dist } },
        performance: { printFileSize: false },
      }),
    });
    await builder.build();
    const files = await readdir(dist, { recursive: true });
    const styles = files.filter((file) => file.endsWith(".css"));
    const scripts = files.filter((file) => file.endsWith(".js"));
    expect(scripts.length).toBeGreaterThan(0);
    const css = (
      await Promise.all(
        styles.map((file) => readFile(join(dist, file), "utf8")),
      )
    ).join("\n");
    expect(css).toContain("--dui-color-canvas:");
    expect(css).toContain(".dui-button");
    expect(css).not.toMatch(/@layer\b/);
    for (const script of scripts) {
      expect(await readFile(join(dist, script), "utf8")).not.toContain(
        "Object.hasOwn(",
      );
    }
  } finally {
    await rm(dist, { recursive: true, force: true });
  }
});
