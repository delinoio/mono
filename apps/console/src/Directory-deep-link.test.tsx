// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import {
  OrganizationKind,
  OrganizationRole,
  OrganizationSchema,
  OrganizationService,
} from "@delino/accounts-protos/v1/organization_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { afterEach, expect, test } from "@rstest/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen } from "@testing-library/react";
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
import { organizationPath, productTarget } from "./catalog.ts";
import { Directory } from "./Directory.tsx";
import { I18nProvider } from "./i18n.ts";

const owner = {
  membershipId: "owner",
  userId: "viewer",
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
  organizationId: MOCK_IDS.acme,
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
    queryClient.clear();
  }
});

test("resolves percent-encoded product resource segments", () => {
  const org = create(OrganizationSchema, team);
  expect(productTarget(org, ["sandrun", "dev%2Dsessions"])).toBe(
    "/orgs/studio/sandrun/dev-sessions",
  );
  expect(productTarget(org, ["sandrun", "dev%2dsessions"])).toBe(
    "/orgs/studio/sandrun/dev-sessions",
  );
  expect(productTarget(org, ["sandrun", "dev%2Fsessions"])).toBeUndefined();
  expect(productTarget(org, ["sandrun", "%2E%2E"])).toBeUndefined();
  expect(productTarget(org, ["sandrun", "dev%ZZsessions"])).toBeUndefined();
});

function trackingTransport(calls: string[]): Transport {
  const mock = createMockTransport({ fillAcmeRoster: false });
  return {
    ...mock,
    unary(method, ...args) {
      if (method.name === DevSessionService.method.listDevSessions.name) {
        calls.push((args[3] as { organizationId: string }).organizationId);
      }
      return mock.unary(method, ...args);
    },
  };
}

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

function mount(path: string, calls: string[]) {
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
  const sandrunTransport = trackingTransport(calls);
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

for (const scenario of [
  {
    name: "team ID",
    path: `/orgs/${team.organizationId}/sandrun/dev%2Dsessions`,
    canonical: "/orgs/studio/sandrun/dev-sessions",
    organizationId: team.organizationId,
  },
  {
    name: "personal product",
    path: "/products/sandrun/dev%2Dsessions",
    canonical: "/orgs/personal-me/sandrun/dev-sessions",
    organizationId: personal.organizationId,
  },
  {
    name: "team slug",
    path: "/orgs/studio/sandrun/dev%2Dsessions",
    canonical: "/orgs/studio/sandrun/dev%2Dsessions",
    organizationId: team.organizationId,
  },
  {
    name: "personal slug",
    path: "/orgs/personal-me/sandrun/dev%2Dsessions",
    canonical: "/orgs/personal-me/sandrun/dev%2Dsessions",
    organizationId: personal.organizationId,
  },
  {
    name: "plain team ID",
    path: `/orgs/${team.organizationId}/sandrun/dev-sessions`,
    canonical: "/orgs/studio/sandrun/dev-sessions",
    organizationId: team.organizationId,
  },
  {
    name: "plain personal product",
    path: "/products/sandrun/dev-sessions",
    canonical: "/orgs/personal-me/sandrun/dev-sessions",
    organizationId: personal.organizationId,
  },
]) {
  test(`opens Dev sessions from the encoded hyphen link using the ${scenario.name}`, async () => {
    const calls: string[] = [];
    mount(scenario.path, calls);
    expect(
      await screen.findByRole("heading", { name: "Dev sessions" }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe(scenario.canonical);
    expect(calls).toEqual([scenario.organizationId]);
  });
}
