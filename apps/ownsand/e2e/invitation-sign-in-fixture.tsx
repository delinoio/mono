// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  type AcceptInvitationRequest,
  MemberService,
} from "@delino/ownsand-protos/v1/member_pb";
import { LogtoProvider } from "@logto/react";
import { QueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { LogtoBridge, useAuth } from "../src/auth.tsx";
import { CONSOLE_CONFIG } from "../src/build-config.ts";
import { AuthMode } from "../src/config.ts";
import { FakeLogtoClient } from "../src/logto-client.fixture.ts";
import { createMockTransport, MOCK_USER } from "../src/mock/mock-api.ts";

const params = new URLSearchParams(location.search);
const callback = params.has("callback");
const heldAcceptance = params.has("held-acceptance");
const endedSession = params.has("ended-session");
const logtoConfig = { endpoint: "https://logto.test", appId: "app" };
const signInSessionKey = `logto:${logtoConfig.appId}:signInSession`;
type SignInOutcome = "redirect" | "fail" | "complete";
const callsKey = "ownsand-e2e-invitation-sign-in-calls";
const mock = createMockTransport();
const queryClient = heldAcceptance ? new QueryClient() : undefined;
queryClient?.getMutationCache().subscribe(({ mutation }) => {
  if (mutation?.state.status === "success") {
    document.documentElement.dataset.acceptanceSucceeded = "true";
  }
});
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
      if (heldAcceptance) {
        await new Promise<void>((resolve) => {
          window.addEventListener(
            `ownsand-e2e-release-acceptance:${invitationSecret}`,
            () => resolve(),
            {
              once: true,
            },
          );
        });
      }
      if (endedSession) {
        throw new ConnectError("session ended", Code.Unauthenticated);
      }
    }
    return mock.unary(method, ...args);
  },
};

let signInAttempts = 0;

class InvitationLogtoClient extends FakeLogtoClient {
  override isAuthenticated = async () => endedSession || heldAcceptance;
  override isSignInRedirected = async () =>
    sessionStorage.getItem(signInSessionKey) !== null;
  override handleSignInCallback = async () => {
    sessionStorage.removeItem(signInSessionKey);
  };
  override getIdTokenClaims = async () => ({ sub: MOCK_USER });
  override signIn = async (redirectUri: string) => {
    document.documentElement.dataset.signInAttempts = String(++signInAttempts);
    const outcome = await new Promise<SignInOutcome>((resolve) => {
      window.addEventListener(
        "ownsand-e2e-finish-sign-in",
        (event) => resolve((event as CustomEvent<SignInOutcome>).detail),
        { once: true },
      );
    });
    if (outcome === "fail") {
      throw new Error("fixture sign-in failed");
    }
    if (outcome === "redirect") {
      sessionStorage.setItem(
        signInSessionKey,
        JSON.stringify({
          redirectUri,
          codeVerifier: "fixture",
          state: "fixture",
        }),
      );
      // Reload the document to discard page memory before mounting the callback.
      location.assign("/invitation-sign-in.html?callback");
    }
  };
  override getAccessToken = async () => {
    throw new Error("fixture token request failed");
  };
}

function TokenRequestProbe() {
  const { getAccessToken } = useAuth();
  useEffect(() => {
    async function requestToken() {
      const token = await getAccessToken();
      document.documentElement.dataset.tokenResult =
        token === undefined ? "unavailable" : "available";
    }
    window.addEventListener("ownsand-e2e-request-token", requestToken);
    return () => {
      window.removeEventListener("ownsand-e2e-request-token", requestToken);
    };
  }, [getAccessToken]);
  return null;
}

function InvitationSignInFixture() {
  return (
    <LogtoProvider
      config={logtoConfig}
      LogtoClientClass={InvitationLogtoClient as never}
    >
      <LogtoBridge>
        <TokenRequestProbe />
        <Console
          config={{
            ...CONSOLE_CONFIG,
            authMode: AuthMode.Logto,
            logto: { ...logtoConfig, scopes: [] },
          }}
          transport={transport}
          {...(queryClient ? { queryClient } : {})}
        />
      </LogtoBridge>
    </LogtoProvider>
  );
}

const invitationPath = `/invitations/accept${location.hash}`;
if (heldAcceptance) {
  history.replaceState({ entry: "organizations" }, "", "/");
  history.pushState(null, "", invitationPath);
} else {
  history.replaceState(null, "", callback ? "/callback" : invitationPath);
}
const root = document.getElementById("root");
if (!root) throw new Error("Missing #root element");
createRoot(root).render(<InvitationSignInFixture />);
