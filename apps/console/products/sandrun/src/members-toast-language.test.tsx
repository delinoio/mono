// SPDX-License-Identifier: Apache-2.0
import { createClient, type Transport } from "@connectrpc/connect";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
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

interface I18nState {
  setLanguage(lang: string): Promise<void>;
}

/** Reports the latest i18n state to the test. */
function I18nProbe({ onState }: { onState: (state: I18nState) => void }) {
  onState(useI18n());
  return null;
}

beforeEach(() => {
  // The toast queue is module state, so a persistent notice of an earlier
  // test would otherwise appear in the region of the next one.
  toast.dismiss();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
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

/** Holds the response of one RPC until the test releases it. */
function holdMethod(base: Transport, methodName: string) {
  let release!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      if (method.name === methodName) await held;
      return base.unary(method, ...args);
    },
  };
  return { transport, release };
}

/**
 * Renders the console on the members page of an organization with one pending
 * invitation and starts a revoke that the transport holds.
 */
async function startHeldRevoke() {
  const mock = createMockTransport();
  await createClient(MemberService, mock).createInvitation({
    organizationId: ACME,
    role: Role.MEMBER,
  });
  const { transport, release } = holdMethod(
    mock,
    MemberService.method.revokeInvitation.name,
  );
  const initial = await loadInitialLanguage(["en-US"]);
  let i18n: I18nState | undefined;
  window.history.replaceState(null, "", `/orgs/${ACME}/members`);
  render(
    <AuthContextProvider value={auth}>
      <I18nProvider initial={initial}>
        <I18nProbe onState={(state) => (i18n = state)} />
        <Console
          config={{
            apiOrigin: "https://api.test",
            authMode: AuthMode.Mock,
            logto: undefined,
          }}
          transport={transport}
          queryClient={
            new QueryClient({
              defaultOptions: {
                queries: { retry: false },
                mutations: { retry: false },
              },
            })
          }
        />
      </I18nProvider>
    </AuthContextProvider>,
  );
  await click(await screen.findByRole("button", { name: "Revoke" }));
  return {
    release: async () => {
      await act(async () => {
        release();
      });
      await settle();
    },
    /** Selects French while the request is still pending. */
    async switchToFrench() {
      await act(async () => {
        await i18n!.setLanguage("fr");
      });
      await settle();
    },
  };
}

// Rendering the whole console loads the French catalog chunk while an RPC is
// held. That is slow when CI runs every test file in parallel, so the limit
// covers CPU starvation only; every step has its own bounded wait.
const SLOW_CI_TEST_TIMEOUT_MS = 20_000;

describe(
  "the member success notice uses the language active at completion",
  () => {
    test("shows the revoke notice in the language selected after leaving Members", async () => {
      const revoke = await startHeldRevoke();
      await click(screen.getByRole("link", { name: "Overview" }));
      expect(window.location.pathname).toBe(`/orgs/${ACME}`);
      await revoke.switchToFrench();
      await revoke.release();
      expect(
        await screen.findAllByText("L’invitation a été révoquée."),
      ).toHaveLength(1);
      expect(screen.queryByText("Invitation revoked.")).toBeNull();
    });
  },
  SLOW_CI_TEST_TIMEOUT_MS,
);
