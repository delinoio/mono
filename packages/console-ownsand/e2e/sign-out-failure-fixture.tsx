// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { LogtoProvider } from "@logto/react";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { LogtoBridge } from "../src/auth.tsx";
import { CONSOLE_CONFIG } from "../src/build-config.ts";
import { AuthMode } from "../src/config.ts";
import { FakeLogtoClient } from "../src/logto-client.fixture.ts";
import { createMockTransport, MOCK_USER } from "../src/mock/mock-api.ts";

const logto = { endpoint: "https://logto.test", appId: "app", scopes: [] };
const documentData = document.documentElement.dataset;
let signedIn = true;
let signOutAttempts = 0;

/**
 * Like `@logto/client`: sign-out clears the local tokens first and then
 * discovers the end-session endpoint. The first discovery request fails.
 */
class SignOutLogtoClient extends FakeLogtoClient {
  override isAuthenticated = async () => signedIn;
  override getIdTokenClaims = async () => ({ sub: MOCK_USER });
  override signOut = async (postLogoutRedirectUri?: string) => {
    signedIn = false;
    documentData.signOutAttempts = String(++signOutAttempts);
    documentData.signOutRedirectUri = postLogoutRedirectUri ?? "";
    if (signOutAttempts === 1) {
      throw new TypeError("Fixture discovery failed.");
    }
  };
}

const root = document.getElementById("root");
if (!root) throw new Error("Missing #root element");
createRoot(root).render(
  <LogtoProvider config={logto} LogtoClientClass={SignOutLogtoClient as never}>
    <LogtoBridge>
      <Console
        config={{ ...CONSOLE_CONFIG, authMode: AuthMode.Logto, logto }}
        transport={createMockTransport()}
      />
    </LogtoBridge>
  </LogtoProvider>,
);
