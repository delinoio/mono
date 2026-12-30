// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider } from "./i18n.ts";
import source from "../i18n/messages/en.json";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const ACME = MOCK_IDS.acme;
const auth: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: MOCK_USER,
  signIn: async () => {},
  signInFailed: false,
  signOutFailed: false,
  signOut: async () => {},
  getAccessToken: async () => "token",
};

const ENGLISH_UNAVAILABLE =
  "SandCrew is not available right now. Try again in a moment. (unavailable)";
const KOREAN_UNAVAILABLE =
  "지금은 SandCrew를 사용할 수 없습니다. 잠시 후 다시 시도하세요. (unavailable)";

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

async function settle(ms = 40) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

/** Selects Korean in the language menu while a request is still pending. */
async function switchToKorean() {
  await click(screen.getByRole("combobox", { name: "Language" }));
  await click(await screen.findByRole("option", { name: "한국어" }));
  // The Korean catalog is a separate chunk that loads on selection.
  await screen.findByRole("combobox", { name: "언어" });
}

/** Holds the ResumeSession reply, then fails it as unavailable on release. */
function failResumeAfterHold(base: Transport) {
  let release!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      if (method.name === SessionService.method.resumeSession.name) {
        await held;
        throw new ConnectError("the service is down", Code.Unavailable);
      }
      return base.unary(method, ...args);
    },
  };
  return { transport, release };
}

async function renderPausedChat(transport: Transport) {
  window.history.replaceState(
    null,
    "",
    `/orgs/${ACME}/sessions/${MOCK_IDS.pausedSession}`,
  );
  render(
    <AuthContextProvider value={auth}>
      <I18nProvider initial={{ lang: "en", messages: source }}>
        <Console
          config={{
            apiOrigin: "https://api.test",
            authMode: AuthMode.Mock,
            logto: undefined,
          }}
          transport={transport}
          queryClient={
            new QueryClient({ defaultOptions: { queries: { retry: false } } })
          }
        />
      </I18nProvider>
    </AuthContextProvider>,
  );
  const banner = await screen.findByRole("status", { name: "Session state" });
  await click(within(banner).getByRole("button", { name: "Resume again" }));
}

// Each test renders the whole console, then loads the Korean catalog chunk
// while an RPC is held, which is slow when CI runs every test file in
// parallel. Every step has its own bounded wait, so the larger limit only
// covers CPU starvation and cannot hide a hang.
const SLOW_CI_TEST_TIMEOUT_MS = 20_000;

describe(
  "chat action error toasts use the language active at failure",
  () => {
    test("shows the failed resume in the language selected while it was pending", async () => {
      const { transport, release } = failResumeAfterHold(
        createMockTransport({ agentStepMs: 5 }),
      );
      await renderPausedChat(transport);
      await switchToKorean();
      await act(async () => {
        release();
      });
      await settle();
      expect(await screen.findByText(KOREAN_UNAVAILABLE)).toBeTruthy();
      expect(screen.queryByText(ENGLISH_UNAVAILABLE)).toBeNull();
    });

    test("shows no toast when the user left the chat before the action failed", async () => {
      const { transport, release } = failResumeAfterHold(
        createMockTransport({ agentStepMs: 5 }),
      );
      await renderPausedChat(transport);
      await switchToKorean();
      await click(screen.getAllByRole("link", { name: /세션/ })[0]!);
      expect(window.location.pathname).not.toContain(MOCK_IDS.pausedSession);
      await act(async () => {
        release();
      });
      await settle();
      expect(screen.queryByText(KOREAN_UNAVAILABLE)).toBeNull();
      expect(screen.queryByText(ENGLISH_UNAVAILABLE)).toBeNull();
    });
  },
  SLOW_CI_TEST_TIMEOUT_MS,
);
