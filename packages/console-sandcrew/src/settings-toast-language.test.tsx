// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { TransportProvider } from "@connectrpc/connect-query";
import type { Transport } from "@connectrpc/connect";
import { NotificationService } from "@delino/sandcrew-protos/v1/notification_pb";
import {
  OrganizationSchema,
  OrganizationService,
} from "@delino/sandcrew-protos/v1/organization_pb";
import { Role } from "@delino/sandcrew-protos/v1/common_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { ToastRegion } from "delino-ui/toast";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { LanguageSelect } from "./components/language-select.tsx";
import { OrgContextProvider } from "./components/shell.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider } from "./i18n.ts";
import source from "../i18n/messages/en.json";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { UserSettingsPage } from "./pages/settings-user.tsx";
import { RouteId, RouterProvider, useRouter } from "./router.tsx";
import type { PushEnvironment } from "./web-push.ts";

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

function renderConsole(transport: Transport) {
  window.history.replaceState(null, "", `/orgs/${ACME}/settings/organization`);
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
            new QueryClient({
              defaultOptions: { queries: { retry: false } },
            })
          }
        />
      </I18nProvider>
    </AuthContextProvider>,
  );
}

/** Starts a save of the organization settings that the transport holds. */
async function startHeldOrganizationSave(transport: Transport) {
  renderConsole(transport);
  await click(
    await screen.findByRole("combobox", {
      name: "Paused-session retention",
    }),
  );
  await click(await screen.findByRole("option", { name: "Unlimited" }));
  await click(screen.getByRole("button", { name: "Save settings" }));
}

const pushEnvironment: PushEnvironment = {
  hasPushManager: true,
  notification: {
    permission: "granted",
    requestPermission: async () => "granted",
  },
  serviceWorker: {
    register: async () =>
      ({
        pushManager: {
          getSubscription: async () => null,
          subscribe: async () => ({
            endpoint: "https://push.example.com/send/abc",
            getKey: () => new Uint8Array([1, 2, 3]).buffer,
          }),
        },
      }) as unknown as ServiceWorkerRegistration,
  },
};

/**
 * Renders the notification settings with a language menu and a button that
 * leaves the page, like the console shell does, and starts the opt-in.
 */
async function startHeldPushOptIn(transport: Transport) {
  const organization = create(OrganizationSchema, {
    organizationId: ACME,
    name: "Acme Robotics",
    callerRole: Role.OWNER,
  });
  function Page() {
    const { route, navigate } = useRouter();
    return (
      <>
        <LanguageSelect />
        <ToastRegion aria-label="Notifications" />
        <button
          type="button"
          onClick={() => navigate(`/orgs/${ACME}/sessions`)}
        >
          Leave the page
        </button>
        {route.id === RouteId.SettingsUser ? (
          <UserSettingsPage pushEnvironment={pushEnvironment} />
        ) : null}
      </>
    );
  }
  window.history.replaceState(null, "", `/orgs/${ACME}/settings`);
  render(
    <AuthContextProvider value={auth}>
      <I18nProvider initial={{ lang: "en", messages: source }}>
        <TransportProvider transport={transport}>
          <QueryClientProvider
            client={
              new QueryClient({
                defaultOptions: { queries: { retry: false } },
              })
            }
          >
            <RouterProvider>
              <OrgContextProvider
                value={{
                  organizationId: ACME,
                  organization,
                  role: Role.OWNER,
                  userId: MOCK_USER,
                  leaveOnNotFound: () => false,
                }}
              >
                <Page />
              </OrgContextProvider>
            </RouterProvider>
          </QueryClientProvider>
        </TransportProvider>
      </I18nProvider>
    </AuthContextProvider>,
  );
  await click(
    await screen.findByRole("button", {
      name: "Turn on notifications on this browser",
    }),
  );
}

// Each test renders the whole console, then loads the Korean catalog chunk
// while an RPC is held. That is a few hundred milliseconds on an idle machine,
// but about ten times slower when CI runs every test file in parallel, so the
// 5 second default expired before the first assertion (and, under heavy CPU
// load, for both tests). Every step already has its own bounded wait, so the
// larger limit only covers CPU starvation and cannot hide a hang. Keep it as
// long as the tests run in the shared parallel suite.
const SLOW_CI_TEST_TIMEOUT_MS = 20_000;

describe(
  "success toasts use the language active at completion",
  () => {
    const heldOrganizationSave = () =>
      holdMethod(
        createMockTransport({ agentStepMs: 5 }),
        OrganizationService.method.updateOrganizationSettings.name,
      );
    const heldPushRegistration = () =>
      holdMethod(
        createMockTransport({ agentStepMs: 5 }),
        NotificationService.method.registerPushSubscription.name,
      );

    async function releaseAndSettle(release: () => void) {
      await act(async () => {
        release();
      });
      await settle();
    }

    test("shows the organization settings toast in the language selected during the save", async () => {
      const { transport, release } = heldOrganizationSave();
      await startHeldOrganizationSave(transport);
      await switchToKorean();
      await releaseAndSettle(release);
      expect(await screen.findByText("설정이 저장되었습니다.")).toBeTruthy();
      expect(screen.queryByText("Settings saved")).toBeNull();
    });

    test("shows the organization settings toast in the language selected after leaving the page", async () => {
      const { transport, release } = heldOrganizationSave();
      await startHeldOrganizationSave(transport);
      await click(screen.getByRole("link", { name: "Sessions" }));
      expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
      await switchToKorean();
      await releaseAndSettle(release);
      expect(await screen.findAllByText("설정이 저장되었습니다.")).toHaveLength(
        1,
      );
      expect(screen.queryByText("Settings saved")).toBeNull();
    });

    test("shows the notifications toast in the language selected during the opt-in", async () => {
      const { transport, release } = heldPushRegistration();
      await startHeldPushOptIn(transport);
      await switchToKorean();
      await releaseAndSettle(release);
      expect(
        await screen.findByText("이 브라우저에서 알림이 켜져 있습니다"),
      ).toBeTruthy();
      expect(
        screen.queryByText("Notifications are on for this browser"),
      ).toBeNull();
    });

    test("shows the notifications toast in the language selected after leaving the page", async () => {
      const { transport, release } = heldPushRegistration();
      await startHeldPushOptIn(transport);
      await click(screen.getByRole("button", { name: "Leave the page" }));
      expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
      await switchToKorean();
      await releaseAndSettle(release);
      expect(
        await screen.findAllByText("이 브라우저에서 알림이 켜져 있습니다"),
      ).toHaveLength(1);
      expect(
        screen.queryByText("Notifications are on for this browser"),
      ).toBeNull();
    });
  },
  SLOW_CI_TEST_TIMEOUT_MS,
);
