// SPDX-License-Identifier: Apache-2.0
import { fileURLToPath } from "node:url";
import { defineConfig, mergeRsbuildConfig, rspack } from "@rsbuild/core";
import consoleConfig from "../rsbuild.config.ts";

export default defineConfig(async (env) => {
  if (env.command !== "dev")
    throw new Error("Console fixtures require the development server");
  return mergeRsbuildConfig(await consoleConfig(env), {
    dev: { lazyCompilation: false },
    server: {
      setup({ server }) {
        server.middlewares.use((req, res, next) => {
          if (
            req.method !== "POST" ||
            (req.url !== "/delino.ownsand.v1.SandboxService/GetSandbox" &&
              req.url !== "/delino.ownsand.v1.DeviceService/GetDevice")
          ) {
            return next();
          }

          // A unary binary Connect reply with the detail field unset.
          res.writeHead(200, { "Content-Type": "application/proto" });
          res.end(Buffer.alloc(0));
        });
      },
    },
    environments: {
      web: {
        source: {
          entry: {
            index: "./e2e/mock/entry.ts",
            "action-sign-in":
              "../../packages/console-ownsand/e2e/action-sign-in-fixture.tsx",
            "ownsand-auth-storage":
              "../../packages/console-ownsand/e2e/auth-storage-fixture.tsx",
            "device-removal":
              "../../packages/console-ownsand/e2e/device-removal-fixture.tsx",
            "invitation-sign-in":
              "../../packages/console-ownsand/e2e/invitation-sign-in-fixture.tsx",
            "member-row-identity":
              "../../packages/console-ownsand/e2e/member-row-identity-fixture.tsx",
            "sign-out-failure":
              "../../packages/console-ownsand/e2e/sign-out-failure-fixture.tsx",
            "toast-focus":
              "../../packages/console-ownsand/e2e/toast-focus-fixture.tsx",
            "sandrun-auth-storage":
              "../../packages/console-sandrun/e2e/auth-storage-fixture.tsx",
            "github-setup-visit-fixture":
              "../../packages/console-sandrun/e2e/github-setup-visit-fixture.tsx",
            "invitation-visit-fixture":
              "../../packages/console-sandrun/e2e/invitation-visit-fixture.tsx",
            "work-source-refresh-fixture":
              "../../packages/console-sandrun/e2e/work-source-refresh-fixture.tsx",
            "direct-action-fixture":
              "../../packages/console-sandrun/e2e/direct-action-fixture.tsx",
            "ownsand-replacement-fixture":
              "../../packages/console-sandrun/e2e/ownsand-replacement-fixture.tsx",
            "leave-organization-fixture":
              "../../packages/console-sandrun/e2e/leave-organization-fixture.tsx",
            "roster-recheck-fixture":
              "../../packages/console-sandrun/e2e/roster-recheck-fixture.tsx",
            "runner-group-fixture":
              "../../packages/console-sandrun/e2e/runner-group-fixture.tsx",
            "cached-list-actions-fixture":
              "../../packages/console-sandrun/e2e/cached-list-actions-fixture.tsx",
            "toast-viewport-fixture":
              "../../packages/console-sandrun/e2e/toast-viewport-fixture.tsx",
            "sandcrew-auth-storage":
              "../../packages/console-sandcrew/e2e/auth-storage-fixture.tsx",
          },
        },
      },
    },
    tools: {
      rspack: {
        plugins: [
          // The real API suites also use the module entries. Only this
          // server adds controls for holding or failing individual requests.
          new rspack.NormalModuleReplacementPlugin(
            /^\.\/(mock\/mock-api\.ts|App\.tsx)$/,
            (request) => {
              if (
                request.request === "./App.tsx" &&
                request.contextInfo.issuer ===
                  fileURLToPath(
                    new URL(
                      "../../../packages/console-sandrun/src/embed.tsx",
                      import.meta.url,
                    ),
                  )
              ) {
                request.request = "../e2e/embedded-console-fixture.tsx";
                return;
              }
              const product = ["ownsand", "sandrun"].find(
                (name) =>
                  request.contextInfo.issuer ===
                  fileURLToPath(
                    new URL(
                      `../../../packages/console-${name}/src/test-entry.tsx`,
                      import.meta.url,
                    ),
                  ),
              );
              if (!product) return;
              if (request.request === "./App.tsx") {
                if (product === "ownsand")
                  request.request = "../e2e/billing-usage-app-fixture.tsx";
              } else {
                request.request =
                  product === "ownsand"
                    ? "../e2e/pagination-mock.ts"
                    : "../e2e/profile-integration-mock.ts";
              }
            },
          ),
          new rspack.NormalModuleReplacementPlugin(
            /^@logto\/react$/,
            (request) => {
              if (
                request.contextInfo.issuer ===
                fileURLToPath(new URL("../src/App.tsx", import.meta.url))
              ) {
                request.request = fileURLToPath(
                  new URL("./mock/logto.ts", import.meta.url),
                );
              }
            },
          ),
        ],
      },
    },
    source: {
      define: {
        "import.meta.env.PUBLIC_OWNSAND_MOCK_API": JSON.stringify("true"),
        "import.meta.env.PUBLIC_SANDRUN_MOCK_API": JSON.stringify("true"),
        "import.meta.env.PUBLIC_SANDCREW_MOCK_API": JSON.stringify("true"),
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
        "@connectrpc/connect-web$": fileURLToPath(
          new URL("./mock/transport.ts", import.meta.url),
        ),
      },
    },
  });
});
