// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "./index.css";
import { escapeInAppBrowser } from "delino-ui/in-app-browser";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import { ACCOUNTS_API_ORIGIN } from "./api-origin.ts";
import { ACCOUNTS_CONFIG } from "./build-config.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { PaddleCheckout } from "./paddle-checkout.tsx";
import { restoreSavedAppearance } from "./theme.ts";

// Apply any saved Light/Dark appearance preference before the first render.
restoreSavedAppearance();

// Expose the inlined API origin on the document root so the build-time value
// is observable in the running app; the e2e suite reads it. This is not
// user-visible markup.
document.documentElement.dataset.apiOrigin = ACCOUNTS_API_ORIGIN;

const root = document.getElementById("root");
if (!root) {
  throw new Error("Missing #root element");
}

// Load the selected catalog before the first render, so the first render
// shows the selected language.
const initial = await loadInitialLanguage();
await escapeInAppBrowser(initial);

// The provider is above the auth provider, the router and the checkout, so
// every page, including the sign-in callback, uses the selected language.
createRoot(root).render(
  <StrictMode>
    <I18nProvider initial={initial}>
      {window.location.pathname === "/checkout" ? (
        <PaddleCheckout token={ACCOUNTS_CONFIG.paddleClientToken} />
      ) : (
        <App config={ACCOUNTS_CONFIG} />
      )}
    </I18nProvider>
  </StrictMode>,
);
