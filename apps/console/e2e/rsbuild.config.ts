// SPDX-License-Identifier: Apache-2.0
import { fileURLToPath } from "node:url";
import { defineConfig, mergeRsbuildConfig } from "@rsbuild/core";
import consoleConfig from "../rsbuild.config.ts";

export default defineConfig(async (env) => {
  if (env.command !== "dev")
    throw new Error("Console fixtures require the development server");
  return mergeRsbuildConfig(await consoleConfig(env), {
    source: {
      define: {
        "import.meta.env.PUBLIC_LOGTO_ENDPOINT":
          JSON.stringify("https://logto.test"),
        "import.meta.env.PUBLIC_LOGTO_APP_ID": JSON.stringify("console-e2e"),
      },
    },
    resolve: {
      alias: {
        "console-real-connect$": fileURLToPath(
          import.meta.resolve("@connectrpc/connect-web"),
        ),
        "@logto/react$": fileURLToPath(
          new URL("./mock/logto.ts", import.meta.url),
        ),
        "@connectrpc/connect-web$": fileURLToPath(
          new URL("./mock/transport.ts", import.meta.url),
        ),
      },
    },
  });
});
