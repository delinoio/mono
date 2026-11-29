// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { QueryClient } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { MockAuthProvider } from "../src/auth.tsx";
import { AuthMode } from "../src/config.ts";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

declare global {
  interface Window {
    githubSetupVisit: {
      linkCalls: number;
      release: (fail: boolean) => void;
      linkStatus: () => string | undefined;
    };
  }
}

const mock = createMockTransport();
const queryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: Infinity, retry: false } },
});
let release!: (fail: boolean) => void;
const held = new Promise<boolean>((resolve) => {
  release = resolve;
});
const fixture = {
  linkCalls: 0,
  release,
  linkStatus: () => queryClient.getMutationCache().getAll()[0]?.state.status,
};
window.githubSetupVisit = fixture;

const transport: Transport = {
  ...mock,
  async unary(method, ...args) {
    if (method.name === "LinkGitHubInstallation") {
      fixture.linkCalls += 1;
      if (await held) {
        throw new ConnectError(
          "Previous callback failed",
          Code.FailedPrecondition,
        );
      }
    }
    return mock.unary(method, ...args);
  },
};

window.history.replaceState(null, "", `/orgs/${MOCK_IDS.globex}/integrations`);
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <MockAuthProvider>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        queryClient={queryClient}
        transport={transport}
      />
    </MockAuthProvider>
  </StrictMode>,
);
