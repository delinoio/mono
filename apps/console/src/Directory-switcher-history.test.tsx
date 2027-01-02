// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import {
  OrganizationKind,
  OrganizationRole,
  OrganizationService,
} from "@delino/accounts-protos/v1/organization_pb";
import { afterEach, expect, rs, test } from "@rstest/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import sandrunMessages from "../products/sandrun/i18n/messages/en.json";
import { Console as SandRunConsole } from "../products/sandrun/src/App.tsx";
import {
  type Auth,
  AuthContextProvider as SandRunAuthContextProvider,
} from "../products/sandrun/src/auth.tsx";
import { AuthMode } from "../products/sandrun/src/config.ts";
import { I18nProvider as SandRunI18nProvider } from "../products/sandrun/src/i18n.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
} from "../products/sandrun/src/mock/mock-api.ts";
import messages from "../i18n/messages/en.json";
import { organizationPath } from "./catalog.ts";
import { Directory } from "./Directory.tsx";
import { I18nProvider } from "./i18n.ts";

const owner = {
  membershipId: "owner",
  userId: MOCK_USER,
  role: OrganizationRole.OWNER,
};
const personal = {
  organizationId: MOCK_IDS.northwind,
  name: "Personal",
  slug: "personal-me",
  membership: owner,
  kind: OrganizationKind.PERSONAL,
};
const team = {
  organizationId: MOCK_IDS.globex,
  name: "Studio",
  slug: "studio",
  membership: owner,
  kind: OrganizationKind.TEAM,
};

const queryClients: QueryClient[] = [];

afterEach(async () => {
  cleanup();
  for (const queryClient of queryClients.splice(0)) {
    await queryClient.cancelQueries();
    for (const mutation of queryClient.getMutationCache().getAll()) {
      mutation.destroy();
    }
    queryClient.clear();
  }
});

const auth: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: MOCK_USER,
  signIn: async () => {},
  signInFailed: false,
  signOut: async () => {},
  signOutFailed: false,
  getAccessToken: async () => "token",
};

function mount() {
  const path = "/orgs/studio/sandrun/profiles";
  window.history.replaceState(null, "", path);
  const accountsClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  queryClients.push(accountsClient);
  const sandrunClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  queryClients.push(sandrunClient);
  const accountsTransport = createRouterTransport((router) =>
    router.service(OrganizationService, {
      ensurePersonalOrganization: () => ({ organization: personal }),
      listOrganizations: () => ({ organizations: [personal, team] }),
      listOrganizationInvitations: () => ({}),
    }),
  );
  const sandrunTransport = createMockTransport({ fillAcmeRoster: false });
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <TransportProvider transport={accountsTransport}>
        <QueryClientProvider client={accountsClient}>
          <Directory
            modules={{
              sandrun: (org) => (
                <SandRunI18nProvider
                  initial={{ lang: "en", messages: sandrunMessages }}
                >
                  <SandRunAuthContextProvider value={auth}>
                    <SandRunConsole
                      config={{
                        apiOrigin: "https://api.test",
                        authMode: AuthMode.Mock,
                        logto: undefined,
                      }}
                      transport={sandrunTransport}
                      queryClient={sandrunClient}
                      mount={{
                        organizationPath: organizationPath(org.slug),
                        organizationId: org.organizationId,
                      }}
                    />
                  </SandRunAuthContextProvider>
                </SandRunI18nProvider>
              ),
            }}
          />
        </QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );
}

async function openMenuWithEnter(trigger: HTMLButtonElement) {
  trigger.focus();
  fireEvent.keyDown(trigger, { key: "Enter" });
  fireEvent.click(trigger);
  return screen.findByRole("menu");
}

async function pressEnd(menu: HTMLElement) {
  fireEvent.keyDown(menu, { key: "End" });
}

async function historyStep(direction: "back" | "forward") {
  await act(async () => {
    if (direction === "back") window.history.back();
    else window.history.forward();
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
}

test.each([390, 1280])(
  "dismisses the top-bar switcher menus on history changes at %spx",
  async (width) => {
    const compact = width <= 900;
    using _matchMedia = rs
      .spyOn(window, "matchMedia")
      .mockImplementation((query) => ({
        matches:
          compact &&
          (query === "(max-width: 900px)" || query === "(max-width: 760px)"),
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }));

    mount();
    await screen.findByRole("heading", { level: 1, name: "Runner profiles" });
    if (compact) {
      fireEvent.click(screen.getByRole("button", { name: messages.openMenu }));
    }
    const nav = await screen.findByRole("navigation", {
      name: "Organization",
    });
    await act(async () => {
      fireEvent.click(within(nav).getByRole("link", { name: "Integrations" }));
    });
    await screen.findByRole("heading", { level: 1, name: "Integrations" });

    const organizationTrigger = screen.getByRole<HTMLButtonElement>("button", {
      name: "Organization: Studio",
    });
    const productTrigger = screen.getByRole<HTMLButtonElement>("button", {
      name: "Switch product: SandRun",
    });

    for (const scenario of [
      {
        name: "product menu",
        trigger: productTrigger,
        lastAction: "Organization settings",
      },
      {
        name: "organization menu",
        trigger: organizationTrigger,
        lastAction: "Create organization",
      },
    ] as const) {
      // Back from Integrations to Runner profiles.
      const menu = await openMenuWithEnter(scenario.trigger);
      await pressEnd(menu);
      await waitFor(() =>
        expect(document.activeElement).toBe(
          screen.getByRole("menuitem", { name: scenario.lastAction }),
        ),
      );
      expect(scenario.trigger.getAttribute("aria-expanded")).toBe("true");

      await historyStep("back");
      await screen.findByRole("heading", {
        level: 1,
        name: "Runner profiles",
      });
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
      expect(scenario.trigger.getAttribute("aria-expanded")).toBe("false");
      expect(document.activeElement?.getAttribute("role")).not.toBe("menuitem");

      // Forward from Runner profiles to Integrations.
      const forwardMenu = await openMenuWithEnter(scenario.trigger);
      await pressEnd(forwardMenu);
      await waitFor(() =>
        expect(document.activeElement).toBe(
          screen.getByRole("menuitem", { name: scenario.lastAction }),
        ),
      );
      expect(scenario.trigger.getAttribute("aria-expanded")).toBe("true");

      await historyStep("forward");
      await screen.findByRole("heading", { level: 1, name: "Integrations" });
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
      expect(scenario.trigger.getAttribute("aria-expanded")).toBe("false");
      expect(document.activeElement?.getAttribute("role")).not.toBe("menuitem");
    }
  },
);
