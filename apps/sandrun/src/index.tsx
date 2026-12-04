// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "./index.css";
import { bootstrap } from "./bootstrap.tsx";
import { CONSOLE_CONFIG } from "./build-config.ts";
import { AuthMode } from "./config.ts";
import { loadInitialLanguage } from "./i18n.ts";

const root = document.getElementById("root");
if (!root) {
  throw new Error("Missing #root element");
}

void bootstrap({
  root,
  config: CONSOLE_CONFIG,
  // The mock API is a separate chunk that only a mock build loads. The
  // condition compares the inlined build-time value, so the minifier drops
  // the import from every other build; a production build also rejects the
  // mock setting (src/config.ts).
  loadMock: async () => {
    if (
      import.meta.env.PUBLIC_SANDRUN_MOCK_API !== "true" ||
      CONSOLE_CONFIG.authMode !== AuthMode.Mock
    ) {
      return undefined;
    }
    const mock = await import("./mock/mock-api.ts");
    return {
      transport: mock.createMockTransport({
        agentIntegrationPageSize: 200,
        runnerProfileCount: 201,
      }),
      queryClient: mock.createMockQueryClient(),
    };
  },
  loadInitialLanguage: () => loadInitialLanguage(),
});
