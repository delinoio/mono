// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "./index.css";
import { escapeInAppBrowser } from "delino-ui/in-app-browser";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { captureInstallation } from "./installation.ts";
import { App } from "./App.tsx";
import { readConfig } from "./config.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";

const installation = captureInstallation();
const config = readConfig(import.meta.env);
void loadInitialLanguage().then(async (initial) => {
  await escapeInAppBrowser(initial);
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <I18nProvider initial={initial}>
        <App config={config} installation={installation} />
      </I18nProvider>
    </StrictMode>,
  );
});
