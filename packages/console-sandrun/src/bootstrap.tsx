// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import type { QueryClient } from "@tanstack/react-query";
import { escapeInAppBrowser } from "delino-ui/in-app-browser";
import { StrictMode } from "react";
import { createRoot, type Root } from "react-dom/client";
import type { InitialLanguage } from "delino-i18n/react";
import { App } from "./App.tsx";
import type { ConsoleConfig } from "./config.ts";
import { captureInitialEntry } from "./entry.ts";
import { I18nProvider } from "./i18n.ts";

/** The mock API objects that only a mock build creates. */
export interface MockApi {
  transport: Transport;
  queryClient: QueryClient;
}

/**
 * Starts the console. It reads and cleans the entry address (invitation
 * fragment, GitHub setup query) first, before any asynchronous load, so a
 * slow mock chunk or language catalog does not keep a one-time secret in the
 * address bar. The first render then shows the selected language and
 * receives the captured values.
 */
export async function bootstrap({
  root,
  config,
  loadMock,
  loadInitialLanguage,
}: {
  root: HTMLElement;
  config: ConsoleConfig;
  loadMock: () => Promise<MockApi | undefined>;
  loadInitialLanguage: () => Promise<InitialLanguage>;
}): Promise<Root> {
  const entry = captureInitialEntry(window.location, window.history);
  const mock = await loadMock();
  // Load the selected catalog before the first render, so the first render
  // (including the sign-in and callback pages) shows the selected language.
  const initial = await loadInitialLanguage();
  await escapeInAppBrowser(initial);
  const reactRoot = createRoot(root);
  reactRoot.render(
    <StrictMode>
      <I18nProvider initial={initial}>
        <App
          config={config}
          mockTransport={mock?.transport}
          mockQueryClient={mock?.queryClient}
          initialEntry={entry}
        />
      </I18nProvider>
    </StrictMode>,
  );
  return reactRoot;
}
