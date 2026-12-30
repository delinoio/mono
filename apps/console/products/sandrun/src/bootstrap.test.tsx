// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rstest,
  test,
} from "@rstest/core";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import type { QueryClient } from "@tanstack/react-query";
import { createI18n } from "delino-i18n/react";
import registry from "../i18n/locales.json";
import source from "../i18n/messages/en.json";
import { bootstrap } from "./bootstrap.tsx";
import { AuthMode } from "./config.ts";
import { loadInitialLanguage as loadSourceLanguage } from "./i18n.ts";
import {
  createMockQueryClient,
  createMockTransport,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
} from "./mock/mock-api.ts";

const STORAGE_KEY = "delino.language";
const RECORD_KEY = `${STORAGE_KEY}.selection`;
const SESSION_KEY = "sandrun.mock-session";

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

const invitationPath = "/invitations/accept?source=fixture";
const setupPath = "/github/setup#return";
const setupUrl =
  "/github/setup?installation_id=51000001&code=gh_code&state=mock-state#return";

/** A catalog request that the test releases or rejects. */
function heldCatalog() {
  let release!: () => void;
  let fail!: (error: Error) => void;
  const gate = new Promise<void>((resolve, reject) => {
    release = resolve;
    fail = reject;
  });
  const requests: string[] = [];
  const { loadInitialLanguage } = createI18n({
    registry,
    source,
    storageKey: STORAGE_KEY,
    load: async (lang) => {
      requests.push(lang);
      await gate;
      return (await import(`../i18n/messages/${lang}.json`)).default;
    },
  });
  return { loadInitialLanguage, requests, release, fail };
}

let roots: { unmount: () => void }[] = [];
let containers: HTMLElement[] = [];

/**
 * The query clients that the current test created through `loadMock`. React
 * Query keeps an unused query or mutation for its `gcTime` (5 minutes by
 * default) behind a pending timer. The timer keeps the entry, its cached
 * responses and, through the query functions, the mock transport reachable
 * after the render unmounts, so `clearQueryClients` must run in teardown.
 */
const queryClients = new Set<QueryClient>();

function trackQueryClient(queryClient: QueryClient): QueryClient {
  queryClients.add(queryClient);
  return queryClient;
}

/** Creates a mock query client that the teardown disposes of. */
function createTrackedMockQueryClient(): QueryClient {
  return trackQueryClient(createMockQueryClient());
}

async function clearQueryClients() {
  const clients = [...queryClients];
  queryClients.clear();
  for (const queryClient of clients) {
    // A read that is still in flight (a held catalog or a fixture that ended
    // on an early assertion failure) schedules a new gc timer for its query
    // in its finalizer when it settles, even after `clear` destroyed the
    // query. Cancel and settle every active read first, so that nothing
    // settles after the cache is cleared.
    await queryClient.cancelQueries();
    // `MutationCache.clear` drops mutations without cancelling their gc
    // timers, so destroy each mutation first.
    for (const mutation of queryClient.getMutationCache().getAll()) {
      mutation.destroy();
    }
    // `QueryCache.clear` destroys each query, which cancels its gc timer.
    queryClient.clear();
  }
}

/**
 * Unmounts the roots, removes the containers and disposes of the query
 * clients of the current test. The clients are disposed of even when an
 * unmount throws, and a second call has nothing left to do.
 */
async function disposeFixtures() {
  const mounted = roots;
  const attached = containers;
  roots = [];
  containers = [];
  try {
    for (const root of mounted) act(() => root.unmount());
  } finally {
    for (const container of attached) container.remove();
    await clearQueryClients();
  }
}

function startConsole(
  url: string,
  loadInitialLanguage: () => Promise<{
    lang: string;
    messages: Record<string, string>;
  }>,
  signedIn = true,
  transport = createMockTransport(),
  loadMock = async () => ({
    transport,
    queryClient: createTrackedMockQueryClient(),
  }),
) {
  window.history.replaceState(null, "", url);
  if (signedIn) window.sessionStorage.setItem(SESSION_KEY, "signed-in");
  const root = document.createElement("div");
  document.body.append(root);
  containers.push(root);
  const started = bootstrap({
    root,
    config,
    loadMock,
    loadInitialLanguage,
  }).then((reactRoot) => {
    roots.push(reactRoot);
  });
  return { root, started };
}

/** The synthetic values that `setupUrl` carries, as the link request sends them. */
const setupCallback = {
  githubInstallationId: 51000001n,
  code: "gh_code",
  state: "mock-state",
};

/** Records the requests that reach the mock link RPC, whatever the caller does. */
function spyOnLinkRequests(transport: ReturnType<typeof createMockTransport>) {
  const unary = rstest.spyOn(transport, "unary");
  return () =>
    unary.mock.calls
      .filter(([method]) => method.localName === "linkGitHubInstallation")
      .map(([, , , , input]) => input);
}

/**
 * Chooses the organization in the setup picker and submits the link action,
 * then waits until the console leaves the setup page.
 */
async function submitGitHubLink(labels: {
  organization: string;
  link: string;
}) {
  fireEvent.click(
    await screen.findByRole("combobox", { name: labels.organization }),
  );
  fireEvent.click(await screen.findByRole("option", { name: /Globex/ }));
  fireEvent.click(screen.getByRole("button", { name: labels.link }));
  await waitFor(() =>
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.globex}/integrations`,
    ),
  );
}

const address = () =>
  window.location.pathname + window.location.search + window.location.hash;

/** Lets the bootstrap run until it waits for the language catalog. */
async function waitForCatalogRequest(requests: string[]) {
  await waitFor(() => expect(requests.length).toBeGreaterThan(0));
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  try {
    await disposeFixtures();
  } finally {
    window.sessionStorage.clear();
    window.localStorage.clear();
    rstest.restoreAllMocks();
  }
});

describe("bootstrap fixture teardown", () => {
  test("disposes of the mock query client that served a read", async () => {
    let queryClient: QueryClient | undefined;
    const { started } = startConsole(
      "/",
      () => loadSourceLanguage(["en-US"]),
      true,
      createMockTransport(),
      async () => ({
        transport: createMockTransport(),
        queryClient: (queryClient = createTrackedMockQueryClient()),
      }),
    );
    await act(async () => {
      await started;
    });
    // The organization list is a mock read: it filled the client's cache.
    await screen.findByRole("link", { name: /Acme Robotics/ });
    expect(queryClient).toBeDefined();
    const client = queryClient as QueryClient;
    expect(client.getQueryCache().getAll().length).toBeGreaterThan(0);
    const cancel = rstest.spyOn(client, "cancelQueries");

    await disposeFixtures();

    expect(cancel).toHaveBeenCalled();
    expect(client.getQueryCache().getAll()).toEqual([]);
    expect(client.getMutationCache().getAll()).toEqual([]);
    expect(client.isFetching()).toBe(0);
    // The set is empty again, so the teardown of this test has nothing left.
    expect(queryClients.size).toBe(0);
  });
});

describe("bootstrap entry address", () => {
  test("cleans the invitation fragment while the catalog is pending and keeps the secret", async () => {
    window.localStorage.setItem(
      RECORD_KEY,
      JSON.stringify({ lang: "ko", generation: 1 }),
    );
    const catalog = heldCatalog();
    const { root, started } = startConsole(
      `${invitationPath}#secret=${MOCK_INVITATION_SECRET}`,
      catalog.loadInitialLanguage,
    );
    await waitForCatalogRequest(catalog.requests);

    // The catalog is still pending: nothing is rendered, the address is clean.
    expect(root.childElementCount).toBe(0);
    expect(address()).toBe(invitationPath);

    await act(async () => {
      catalog.release();
      await started;
    });

    // The first screen is in the selected language and has the secret.
    const heading = await screen.findByRole("heading", {
      name: (await import("../i18n/messages/ko.json")).default[
        "invitation.title"
      ],
    });
    expect(heading).toBeTruthy();
    expect(address()).toBe(invitationPath);
    const input = screen.getByLabelText<HTMLInputElement>(
      (await import("../i18n/messages/ko.json")).default[
        "invitation.inputLabel"
      ],
    );
    expect(input.value).toBe(MOCK_INVITATION_SECRET);
  });

  test("cleans the GitHub setup query while the catalog is pending and keeps the callback", async () => {
    window.localStorage.setItem(
      RECORD_KEY,
      JSON.stringify({ lang: "ko", generation: 1 }),
    );
    const catalog = heldCatalog();
    const transport = createMockTransport();
    const linkRequests = spyOnLinkRequests(transport);
    const { root, started } = startConsole(
      setupUrl,
      catalog.loadInitialLanguage,
      true,
      transport,
    );
    await waitForCatalogRequest(catalog.requests);

    expect(root.childElementCount).toBe(0);
    expect(address()).toBe(setupPath);

    await act(async () => {
      catalog.release();
      await started;
    });

    // The captured callback reaches the setup page in the selected language:
    // several organizations are eligible, so it offers the picker with the
    // link action, and it does not show the invalid-address alert.
    const korean = (await import("../i18n/messages/ko.json")).default;
    await screen.findByRole("combobox", {
      name: korean["githubSetup.organization"],
    });
    expect(
      screen.getByRole("button", { name: korean["githubSetup.link"] }),
    ).toBeTruthy();
    expect(screen.queryByText(korean["githubSetup.missingDetails"])).toBeNull();
    expect(address()).toBe(setupPath);
    expect(linkRequests()).toEqual([]);

    // The values that reach the link request are the captured ones.
    await submitGitHubLink({
      organization: korean["githubSetup.organization"],
      link: korean["githubSetup.link"],
    });
    expect(linkRequests()).toEqual([
      { organizationId: MOCK_IDS.globex, ...setupCallback },
    ]);
  });

  test.each([
    {
      name: "invitation",
      url: `${invitationPath}#secret=${MOCK_INVITATION_SECRET}`,
      clean: invitationPath,
      secret: MOCK_INVITATION_SECRET,
    },
    { name: "GitHub setup", url: setupUrl, clean: setupPath, secret: null },
  ])(
    "starts the $name route in the source language after the catalog request fails",
    async ({ url, clean, secret }) => {
      window.localStorage.setItem(
        RECORD_KEY,
        JSON.stringify({ lang: "ko", generation: 1 }),
      );
      const catalog = heldCatalog();
      rstest.spyOn(console, "error").mockImplementation(() => {});
      const transport = createMockTransport();
      const linkRequests = spyOnLinkRequests(transport);
      const { root, started } = startConsole(
        url,
        catalog.loadInitialLanguage,
        true,
        transport,
      );
      await waitForCatalogRequest(catalog.requests);
      expect(address()).toBe(clean);

      await act(async () => {
        catalog.fail(new Error("catalog unavailable"));
        await started;
      });

      // The source language shows the entry page of the route.
      await screen.findByText(
        url.startsWith("/github")
          ? source["githubSetup.organization"]
          : source["invitation.title"],
      );
      expect(root.childElementCount).toBeGreaterThan(0);
      expect(address()).toBe(clean);
      // The fallback keeps the captured entry value in the invitation field.
      if (secret !== null) {
        expect(
          screen.getByLabelText<HTMLInputElement>(
            source["invitation.inputLabel"],
          ).value,
        ).toBe(secret);
      } else {
        // The fallback keeps the captured callback for the link request.
        expect(linkRequests()).toEqual([]);
        await submitGitHubLink({
          organization: source["githubSetup.organization"],
          link: source["githubSetup.link"],
        });
        expect(linkRequests()).toEqual([
          { organizationId: MOCK_IDS.globex, ...setupCallback },
        ]);
      }
    },
  );

  test.each([
    {
      name: "invitation fragment",
      url: `${invitationPath}#secret=${MOCK_INVITATION_SECRET}`,
      clean: invitationPath,
    },
    { name: "GitHub setup query", url: setupUrl, clean: setupPath },
  ])(
    "cleans the $name before the mock API chunk loads",
    async ({ url, clean }) => {
      let release!: () => void;
      const gate = new Promise<void>((resolve) => {
        release = resolve;
      });
      const { root, started } = startConsole(
        url,
        () => loadSourceLanguage(["en-US"]),
        true,
        createMockTransport(),
        async () => {
          await gate;
          return {
            transport: createMockTransport(),
            queryClient: createTrackedMockQueryClient(),
          };
        },
      );
      // Lets the bootstrap reach the held mock loader.
      await act(async () => {
        await Promise.resolve();
      });

      // The mock loader is still pending: nothing is rendered, the address is
      // already clean.
      expect(root.childElementCount).toBe(0);
      expect(address()).toBe(clean);

      await act(async () => {
        release();
        await started;
      });
      await waitFor(() => expect(root.childElementCount).toBeGreaterThan(0));
      expect(address()).toBe(clean);
    },
  );

  test("gives the captured secret to the first invitation visit only", async () => {
    const { started } = startConsole(
      `${invitationPath}#secret=${MOCK_INVITATION_SECRET}`,
      () => loadSourceLanguage(["en-US"]),
    );
    await act(async () => {
      await started;
    });
    const heading = await screen.findByRole("heading", {
      name: source["invitation.title"],
    });
    expect(heading).toBeTruthy();
    expect(
      screen.getByLabelText<HTMLInputElement>(source["invitation.inputLabel"])
        .value,
    ).toBe(MOCK_INVITATION_SECRET);

    // Leaving and opening the route again must not bring the secret back.
    const visit = async (path: string) => {
      await act(async () => {
        window.history.pushState(null, "", path);
        window.dispatchEvent(new PopStateEvent("popstate"));
      });
    };
    await visit("/");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    await visit("/invitations/accept");
    expect(
      screen.getByLabelText<HTMLInputElement>(source["invitation.inputLabel"])
        .value,
    ).toBe("");
  });

  test.each([
    {
      name: "replaces the captured secret",
      url: `${invitationPath}#secret=${MOCK_INVITATION_SECRET}`,
    },
    { name: "fills a form that started without a secret", url: invitationPath },
  ])(
    "a newer invitation opened while the catalog is pending $name",
    async ({ url }) => {
      const newerSecret = "synthetic-newer-invitation";
      const transport = createMockTransport();
      const unary = rstest.spyOn(transport, "unary");
      const acceptedSecrets = () =>
        unary.mock.calls
          .filter(([method]) => method.localName === "acceptInvitation")
          .map(([, , , , input]) => input);
      window.localStorage.setItem(
        RECORD_KEY,
        JSON.stringify({ lang: "ko", generation: 1 }),
      );
      const catalog = heldCatalog();
      const { started } = startConsole(
        url,
        catalog.loadInitialLanguage,
        true,
        transport,
      );
      await waitForCatalogRequest(catalog.requests);
      expect(address()).toBe(invitationPath);

      // The same tab opens another link while nothing listens for it yet.
      window.history.pushState(
        null,
        "",
        `${invitationPath}#secret=${newerSecret}`,
      );
      await act(async () => {
        catalog.release();
        await started;
      });

      const korean = (await import("../i18n/messages/ko.json")).default;
      const input = await screen.findByLabelText<HTMLInputElement>(
        korean["invitation.inputLabel"],
      );
      expect(input.value).toBe(newerSecret);
      expect(address()).toBe(invitationPath);
      expect(acceptedSecrets()).toEqual([]);

      await act(async () => {
        screen.getByRole("button", { name: korean["invitation.join"] }).click();
      });
      await waitFor(() =>
        expect(acceptedSecrets()).toEqual([{ invitationSecret: newerSecret }]),
      );
    },
  );

  test("leaves an ordinary route address and startup unchanged", async () => {
    const replace = rstest.spyOn(window.history, "replaceState");
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const { root, started } = startConsole(
      "/?source=fixture#section",
      async () => {
        await gate;
        return loadSourceLanguage(["en-US"]);
      },
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(replace.mock.calls).toEqual([
      [null, "", "/?source=fixture#section"],
    ]);
    expect(root.childElementCount).toBe(0);

    await act(async () => {
      release();
      await started;
    });
    await screen.findByRole("link", { name: /Acme Robotics/ });
    expect(address()).toBe("/?source=fixture#section");
  });

  test("discards the captured entry when the user is signed out", async () => {
    const { root, started } = startConsole(
      `${invitationPath}#secret=${MOCK_INVITATION_SECRET}`,
      () => loadSourceLanguage(["en-US"]),
      false,
    );
    await act(async () => {
      await started;
    });
    await screen.findByText("Sign in, then open the invitation link again.");
    expect(root.querySelector('input[type="password"]')).toBeNull();
    expect(screen.queryByLabelText(source["invitation.inputLabel"])).toBeNull();
    expect(address()).toBe(invitationPath);
    expect(document.body.textContent).not.toContain(MOCK_INVITATION_SECRET);

    // The sign-in branch only hides the form. Turn the same route
    // authenticated without a page load, which keeps its component state:
    // the mock sign-in does that when the session storage rejects the write.
    // The form that comes back must be empty, so the discarded value lives
    // neither in the document nor in the state of the route.
    rstest.spyOn(window.sessionStorage, "setItem").mockImplementation(() => {
      throw new DOMException("storage unavailable", "SecurityError");
    });
    await act(async () => {
      screen.getByRole("button", { name: source["signIn.action"] }).click();
    });
    const input = await screen.findByLabelText<HTMLInputElement>(
      source["invitation.inputLabel"],
    );
    expect(input.value).toBe("");
    expect(address()).toBe(invitationPath);
    expect(document.body.textContent).not.toContain(MOCK_INVITATION_SECRET);
  });
});
