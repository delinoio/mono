// SPDX-License-Identifier: Apache-2.0
import "@apps/gateway/console.css";
import { escapeInAppBrowser } from "delino-ui/in-app-browser";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import { readConsoleConfig } from "./config.ts";
import { LanguageProvider, loadInitialLanguage } from "./i18n.tsx";

const element = document.getElementById("root");
if (!element) {
  throw new Error("Missing #root element");
}

const root = createRoot(element);

const config = readConsoleConfig(import.meta.env, {
  production: import.meta.env.PROD === true,
});

// The embedded console closes its dialogs in an effect cleanup. Strict Mode
// repeats effects in development, and the queued close event would remove the
// dialog that just opened. Add Strict Mode when the console supports it.
// Load the selected catalog first, so that the first render uses it.
void loadInitialLanguage().then(async (initial) => {
  await escapeInAppBrowser(initial);
  root.render(
    <LanguageProvider initial={initial}>
      <App config={config} />
    </LanguageProvider>,
  );
});
