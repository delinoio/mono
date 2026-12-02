// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "./index.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import { CONSOLE_CONFIG } from "./build-config.ts";
import { AuthMode } from "./config.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";

const root = document.getElementById("root");
if (!root) {
  throw new Error("Missing #root element");
}

async function start() {
  // The mock API is a separate chunk that only a mock build loads. The
  // condition compares the inlined build-time value, so the minifier drops
  // the import from every other build; a production build also rejects the
  // mock setting (src/config.ts).
  const mock =
    import.meta.env.PUBLIC_SANDRUN_MOCK_API === "true" &&
    CONSOLE_CONFIG.authMode === AuthMode.Mock
      ? await import("./mock/mock-api.ts")
      : undefined;
  const mockTransport = mock?.createMockTransport({
    agentIntegrationPageSize: 200,
    runnerProfileCount: 201,
  });
  const mockQueryClient = mock?.createMockQueryClient();
  // Load the selected catalog before the first render, so the first render
  // (including the sign-in and callback pages) shows the selected language.
  const initial = await loadInitialLanguage();
  createRoot(root!).render(
    <StrictMode>
      <I18nProvider initial={initial}>
        <App
          config={CONSOLE_CONFIG}
          mockTransport={mockTransport}
          mockQueryClient={mockQueryClient}
        />
      </I18nProvider>
    </StrictMode>,
  );
}

void start();
