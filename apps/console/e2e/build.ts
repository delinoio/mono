// SPDX-License-Identifier: Apache-2.0
import { createRsbuild, loadConfig, mergeRsbuildConfig } from "@rsbuild/core";
import { resolve } from "node:path";

const { content } = await loadConfig({ command: "build" });
const [, , output, app, platform] = process.argv;
const env = Object.fromEntries(
  Object.entries(process.env).filter(([name]) => name.startsWith("PUBLIC_")),
);
const builder = await createRsbuild({
  rsbuildConfig: mergeRsbuildConfig(content, {
    source: {
      define: { "import.meta.env": JSON.stringify(app ? { platform } : env) },
      ...(app && {
        preEntry: [resolve(import.meta.dirname, "mobile/init.mjs")],
      }),
    },
    ...(app && {
      resolve: {
        alias: {
          "@tauri-apps/api/core$": resolve(
            import.meta.dirname,
            `mobile/${app}.mjs`,
          ),
        },
      },
    }),
    output: { cleanDistPath: false, distPath: { root: output } },
    performance: { printFileSize: false },
  }),
});
await builder.build();
