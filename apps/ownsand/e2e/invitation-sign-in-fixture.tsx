// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  type AcceptInvitationRequest,
  MemberService,
} from "@delino/ownsand-protos/v1/member_pb";
import { useState } from "react";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { AuthContextProvider } from "../src/auth.tsx";
import { CONSOLE_CONFIG } from "../src/build-config.ts";
import { createMockTransport, MOCK_USER } from "../src/mock/mock-api.ts";

const params = new URLSearchParams(location.search);
const callback = params.has("callback");
const endedSession = params.has("ended-session");
const callsKey = "ownsand-e2e-invitation-sign-in-calls";
const mock = createMockTransport();
const transport: typeof mock = {
  ...mock,
  async unary(method, ...args) {
    if (
      method.parent.typeName === MemberService.typeName &&
      method.name === MemberService.method.acceptInvitation.name
    ) {
      const { invitationSecret } = args[3] as AcceptInvitationRequest;
      const calls = JSON.parse(sessionStorage.getItem(callsKey) ?? "[]");
      sessionStorage.setItem(
        callsKey,
        JSON.stringify([...calls, invitationSecret]),
      );
      if (endedSession) {
        throw new ConnectError("session ended", Code.Unauthenticated);
      }
    }
    return mock.unary(method, ...args);
  },
};

function InvitationSignInFixture() {
  const [signInFailed, setSignInFailed] = useState(false);

  async function signIn() {
    setSignInFailed(false);
    const outcome = await new Promise<"redirect" | "fail">((resolve) => {
      window.addEventListener(
        "ownsand-e2e-finish-sign-in",
        (event) => resolve((event as CustomEvent<"redirect" | "fail">).detail),
        { once: true },
      );
    });
    if (outcome === "fail") {
      setSignInFailed(true);
    } else {
      // Reload the document to discard page memory before mounting the callback.
      location.assign("/invitation-sign-in.html?callback");
    }
  }

  return (
    <AuthContextProvider
      value={{
        isLoading: false,
        isAuthenticated: callback || endedSession,
        userId: callback || endedSession ? MOCK_USER : undefined,
        signIn,
        signInFailed,
        signOut: async () => {},
        getAccessToken: async () => undefined,
      }}
    >
      <Console config={CONSOLE_CONFIG} transport={transport} />
    </AuthContextProvider>
  );
}

history.replaceState(
  null,
  "",
  callback ? "/callback" : `/invitations/accept${location.hash}`,
);
const root = document.getElementById("root");
if (!root) throw new Error("Missing #root element");
createRoot(root).render(<InvitationSignInFixture />);
