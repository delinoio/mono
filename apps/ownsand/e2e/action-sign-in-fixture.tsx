// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  BillingReason,
  ErrorDetailSchema,
} from "@delino/ownsand-protos/v1/common_pb";
import { LogtoProvider } from "@logto/react";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { LogtoBridge } from "../src/auth.tsx";
import { CONSOLE_CONFIG } from "../src/build-config.ts";
import { AuthMode } from "../src/config.ts";
import { FakeLogtoClient } from "../src/logto-client.fixture.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
} from "../src/mock/mock-api.ts";

const params = new URLSearchParams(location.search);
const policy = params.has("policy");
const lists = params.has("lists");
const action = policy ? "UpdateAgentVersionPolicy" : "ExportSnapshot";
const logto = { endpoint: "https://logto.test", appId: "app", scopes: [] };
const mock = createMockTransport();
const documentData = document.documentElement.dataset;
let actionAttempts = 0;
let signInAttempts = 0;

const transport: typeof mock = {
  ...mock,
  async unary(method, ...args) {
    // Both lists of the members page end with the same session failure, so
    // the page shows two sign-in controls at once.
    if (
      lists &&
      (method.name === "ListMembers" || method.name === "ListInvitations")
    ) {
      throw new ConnectError("Session ended.", Code.Unauthenticated);
    }
    if (method.name === action) {
      documentData.actionAttempts = String(++actionAttempts);
      switch (params.get("failure")) {
        case "billing":
          throw new ConnectError(
            "The billing account is blocked.",
            Code.ResourceExhausted,
            undefined,
            [
              {
                desc: ErrorDetailSchema,
                value: { billingReason: BillingReason.BLOCKED },
              },
            ],
          );
        case "permission":
          throw new ConnectError("Permission denied.", Code.PermissionDenied);
        case "unauthenticated":
          throw new ConnectError("Session ended.", Code.Unauthenticated);
      }
    }
    return mock.unary(method, ...args);
  },
};

class ActionLogtoClient extends FakeLogtoClient {
  override getIdTokenClaims = async () => ({ sub: MOCK_USER });
  override signIn = async () => {
    documentData.signInAttempts = String(++signInAttempts);
    await new Promise<void>((resolve, reject) => {
      window.addEventListener(
        "ownsand-e2e-settle-action-sign-in",
        (event) => {
          if ((event as CustomEvent<boolean>).detail) {
            resolve();
          } else {
            reject(new Error("Fixture sign-in failed."));
          }
        },
        { once: true },
      );
    });
  };
}

history.replaceState(
  null,
  "",
  `/orgs/${MOCK_IDS.acme}/${policy ? "settings" : lists ? "members" : "snapshots"}`,
);
const root = document.getElementById("root");
if (!root) throw new Error("Missing #root element");
createRoot(root).render(
  <LogtoProvider config={logto} LogtoClientClass={ActionLogtoClient as never}>
    <LogtoBridge>
      <Console
        config={{ ...CONSOLE_CONFIG, authMode: AuthMode.Logto, logto }}
        transport={transport}
      />
    </LogtoBridge>
  </LogtoProvider>,
);
