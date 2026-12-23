// SPDX-License-Identifier: Apache-2.0
import { fileURLToPath } from "node:url";
import { mergeRsbuildConfig } from "@rsbuild/core";
import consoleConfig from "../rsbuild.config.ts";

// Only the browser suite serves fixtures and can select synthetic request failures.
export default mergeRsbuildConfig(consoleConfig, {
  // Compile the console and the RPC fixture together before concurrent tests
  // navigate to either entry.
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
  source: {
    entry: {
      index: "./src/index.tsx",
      "action-sign-in": "./e2e/action-sign-in-fixture.tsx",
      "auth-storage": "./e2e/auth-storage-fixture.tsx",
      "display-name": "./e2e/display-name-fixture.ts",
      "device-limits": "./e2e/device-limits-fixture.ts",
      "device-removal": "./e2e/device-removal-fixture.tsx",
      "enrollment-token": "./e2e/enrollment-token-fixture.ts",
      "invitation-revocation": "./e2e/invitation-revocation-fixture.ts",
      "invitation-sign-in": "./e2e/invitation-sign-in-fixture.tsx",
      "member-row-identity": "./e2e/member-row-identity-fixture.tsx",
      "sandbox-idempotency": "./e2e/sandbox-idempotency-fixture.ts",
      "sandbox-offline": "./e2e/sandbox-offline-fixture.ts",
      "sign-out-failure": "./e2e/sign-out-failure-fixture.tsx",
      "toast-focus": "./e2e/toast-focus-fixture.tsx",
    },
  },
  resolve: {
    alias: {
      "./App.tsx$": fileURLToPath(
        new URL("./billing-usage-app-fixture.tsx", import.meta.url),
      ),
      "./mock/mock-api.ts$": fileURLToPath(
        new URL("./pagination-mock.ts", import.meta.url),
      ),
    },
  },
});
