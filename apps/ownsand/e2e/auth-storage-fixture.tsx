// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "../src/App.tsx";
import { CONSOLE_CONFIG } from "../src/build-config.ts";
import { AuthMode } from "../src/config.ts";
import { I18nProvider, loadInitialLanguage } from "../src/i18n.ts";
import { createMockTransport } from "../src/mock/mock-api.ts";

const params = new URLSearchParams(location.search);
if (params.has("callback")) history.replaceState(null, "", "/callback");
// The invitation link keeps its fragment: the page under test removes it.
if (params.has("invitation")) {
  history.replaceState(null, "", `/invitations/accept${location.hash}`);
}

const root = document.getElementById("root");
if (!root) throw new Error("Missing #root element");

const initial = await loadInitialLanguage();
createRoot(root).render(
  <StrictMode>
    <I18nProvider initial={initial}>
      <App
        config={{
          ...CONSOLE_CONFIG,
          authMode: AuthMode.Logto,
          logto: params.has("unconfigured")
            ? undefined
            : {
                endpoint: "https://logto.test",
                appId: "storage-fixture",
                scopes: [],
              },
        }}
        mockTransport={createMockTransport()}
      />
    </I18nProvider>
  </StrictMode>,
);
