// SPDX-License-Identifier: Apache-2.0
import { createRsbuild, loadConfig, mergeRsbuildConfig } from "@rsbuild/core";

const { content } = await loadConfig({ command: "build" });
const env = Object.fromEntries(
  Object.entries(process.env).filter(([name]) => name.startsWith("PUBLIC_")),
);
const builder = await createRsbuild({
  rsbuildConfig: mergeRsbuildConfig(content, {
    source: { define: { "import.meta.env": JSON.stringify(env) } },
    output: { cleanDistPath: false, distPath: { root: process.argv[2] } },
    performance: { printFileSize: false },
  }),
});
await builder.build();
