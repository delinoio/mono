// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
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

const GLOBEX = MOCK_IDS.globex;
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

type I18nState = ReturnType<typeof useI18n>;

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
 * Renders the console on the settings page of an organization whose limit is
 * 5, edits the limit to `value` and starts a save that the transport holds.
 */
async function startHeldLimitSave(transport: Transport, value: string) {
  const initial = await loadInitialLanguage(["en-US"]);
  let i18n: I18nState | undefined;
  window.history.replaceState(null, "", `/orgs/${GLOBEX}/settings`);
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
  const input = await screen.findByRole<HTMLInputElement>("textbox", {
    name: "Limit per user",
  });
  expect(input.value).toBe("5");
  await act(async () => {
    fireEvent.input(input, { target: { value } });
  });
  await click(screen.getByRole("button", { name: "Save limit" }));
  return {
    /** Selects French while the request is still pending. */
    async switchToFrench() {
      await act(async () => {
        await i18n!.setLanguage("fr");
      });
      await settle();
    },
  };
}

async function holdSettingsUpdate() {
  const mock = createMockTransport();
  // Seed the stored limit before the page loads.
  const { createClient } = await import("@connectrpc/connect");
  await createClient(OrganizationService, mock).updateOrganizationSettings({
    organizationId: GLOBEX,
    settings: { maxDevSessionsPerUser: 5 },
    updateMask: { paths: ["max_dev_sessions_per_user"] },
  });
  return holdMethod(
    mock,
    OrganizationService.method.updateOrganizationSettings.name,
  );
}

async function releaseAndSettle(release: () => void) {
  await act(async () => {
    release();
  });
  await settle();
}

// Each test renders the whole console and loads the French catalog chunk while
// an RPC is held. That is slow when CI runs every test file in parallel, so the
// limit covers CPU starvation only; every step has its own bounded wait.
const SLOW_CI_TEST_TIMEOUT_MS = 20_000;

describe(
  "the dev session limit notice uses the language active at completion",
  () => {
    test("shows the save notice in the language selected while Settings stays open", async () => {
      const { transport, release } = await holdSettingsUpdate();
      const save = await startHeldLimitSave(transport, "4");
      await save.switchToFrench();
      await releaseAndSettle(release);
      expect(
        await screen.findAllByText(
          "La limite de sessions de développement a été enregistrée.",
        ),
      ).toHaveLength(1);
      expect(screen.queryByText("The dev session limit is saved.")).toBeNull();
    });

    test("shows the clear notice in the language selected while Settings stays open", async () => {
      const { transport, release } = await holdSettingsUpdate();
      const save = await startHeldLimitSave(transport, "");
      await save.switchToFrench();
      await releaseAndSettle(release);
      expect(
        await screen.findAllByText(
          "Il n’y a plus de limite de sessions de développement par utilisateur.",
        ),
      ).toHaveLength(1);
    });

    test("shows the save notice in the language selected after leaving Settings", async () => {
      const { transport, release } = await holdSettingsUpdate();
      const save = await startHeldLimitSave(transport, "4");
      await click(screen.getByRole("link", { name: "Overview" }));
      expect(window.location.pathname).toBe(`/orgs/${GLOBEX}`);
      await save.switchToFrench();
      await releaseAndSettle(release);
      expect(
        await screen.findAllByText(
          "La limite de sessions de développement a été enregistrée.",
        ),
      ).toHaveLength(1);
      expect(screen.queryByText("The dev session limit is saved.")).toBeNull();
    });

    test("shows the save notice in English when the language does not change", async () => {
      const { transport, release } = await holdSettingsUpdate();
      await startHeldLimitSave(transport, "4");
      await click(screen.getByRole("link", { name: "Overview" }));
      await releaseAndSettle(release);
      expect(
        await screen.findAllByText("The dev session limit is saved."),
      ).toHaveLength(1);
    });
  },
  SLOW_CI_TEST_TIMEOUT_MS,
);
