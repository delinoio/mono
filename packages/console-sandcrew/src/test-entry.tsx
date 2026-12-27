// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "./index.css";
import { escapeInAppBrowser } from "delino-ui/in-app-browser";
import { Code } from "@connectrpc/connect";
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

function mockSetting(key: string): string | null {
  try {
    return window.sessionStorage.getItem(key);
  } catch {
    return null;
  }
}

/**
 * The response delay of the mock API, so the end-to-end suite can show the
 * loading states. Only mock builds read it.
 */
function mockResponseDelayMs(): number {
  const value = Number(mockSetting("sandcrew.mock-response-delay-ms"));
  return Number.isFinite(value) && value > 0 ? value : 0;
}

async function start() {
  // The mock API is a separate chunk that only a mock build loads. The
  // condition compares the inlined build-time value, so the minifier drops
  // the import from every other build; a production build also rejects the
  // mock setting (src/config.ts).
  const mockTransport =
    import.meta.env.PUBLIC_SANDCREW_MOCK_API === "true" &&
    CONSOLE_CONFIG.authMode === AuthMode.Mock
      ? (await import("./mock/mock-api.ts")).createMockTransport({
          chatActionFixture: () => mockSetting("sandcrew.mock-chat-action"),
          sessionRefreshFixture: () =>
            mockSetting("sandcrew.mock-session-refresh"),
          responseDelayMs: mockResponseDelayMs(),
          singleRowListPages:
            mockSetting("sandcrew.mock-single-row-list-pages") === "true",
          vapidPublicKey: () => mockSetting("sandcrew.mock-vapid-public-key"),
          dropSendMessageResponse: () =>
            mockSetting("sandcrew.mock-drop-send-response") === "true",
          failOrganizations: () => {
            switch (mockSetting("sandcrew.mock-organizations-error")) {
              case "unavailable":
                return Code.Unavailable;
              case "unauthenticated":
                return Code.Unauthenticated;
            }
          },
          repeatOrganizationsToken: () =>
            mockSetting("sandcrew.mock-repeat-organizations-token") === "true",
          failWatchSessions: () => {
            switch (mockSetting("sandcrew.mock-watch-sessions-error")) {
              case "not_found":
                return Code.NotFound;
              case "unavailable":
                return Code.Unavailable;
              case "permission_denied":
                return Code.PermissionDenied;
            }
          },
          failAgentOptions: () =>
            mockSetting("sandcrew.mock-agent-options-fail") === "true",
          removedAgentMode: () =>
            mockSetting("sandcrew.mock-removed-agent-mode"),
          disallowedRunnerProfile: () =>
            mockSetting("sandcrew.mock-disallowed-runner-profile"),
          removedSessionSecret: () =>
            mockSetting("sandcrew.mock-removed-session-secret"),
        })
      : undefined;
  // Load the selected catalog before the first render, so the first render
  // (including the sign-in and callback pages) shows the selected language.
  const initial = await loadInitialLanguage();
  await escapeInAppBrowser(initial);
  createRoot(root!).render(
    <StrictMode>
      <I18nProvider initial={initial}>
        <App config={CONSOLE_CONFIG} mockTransport={mockTransport} />
      </I18nProvider>
    </StrictMode>,
  );
}

void start();
