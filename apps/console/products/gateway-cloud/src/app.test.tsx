// SPDX-License-Identifier: Apache-2.0
import { LogtoProvider } from "@logto/react";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import consoleKorean from "../../../../gateway/i18n/messages/ko.json";
import consoleJapanese from "../../../../gateway/i18n/messages/ja.json";
import korean from "../i18n/messages/ko.json";
import { App, Console } from "./App.tsx";
import { LogtoBridge } from "./auth.tsx";
import GatewayCloud from "./embed.tsx";
import { LanguageProvider, loadInitialLanguage } from "./i18n.tsx";

const CONFIG = {
  apiOrigin: "https://api.example",
  logto: { endpoint: "https://logto.test", appId: "app" },
};
const SESSION_KEY = "logto:app:signInSession";
const DESTINATION_KEY = "delino-gateway.sign-in-destination";

let authenticated: boolean;
let token: () => Promise<string>;
let failStart: boolean;
let failCallback: boolean;
let failSignOut: boolean;
let signIns: string[];
let requests: { url: string; authorization: string | null }[];

/** The SDK binds every method, also those that the console never calls. */
class FakeLogtoClient {
  getRefreshToken = async () => undefined;
  getAccessTokenClaims = async () => undefined;
  getOrganizationToken = async () => undefined;
  getOrganizationTokenClaims = async () => undefined;
  getIdToken = async () => undefined;
  getIdTokenClaims = async () => ({ sub: "alice" });
  fetchUserInfo = async () => undefined;
  clearAccessToken = async () => {};
  clearAllTokens = async () => {};
  isAuthenticated = async () => authenticated;
  getAccessToken = async () => token();
  signIn = async (redirectUri: string) => {
    signIns.push(redirectUri);
    if (failStart) throw new Error("fixture");
  };
  isSignInRedirected = async () =>
    window.sessionStorage.getItem(SESSION_KEY) !== null;
  handleSignInCallback = async () => {
    if (failCallback) throw new Error("fixture");
    window.sessionStorage.removeItem(SESSION_KEY);
    authenticated = true;
  };
  signOut = async () => {
    authenticated = false;
    if (failSignOut) throw new Error("fixture");
  };
}

beforeEach(() => {
  authenticated = true;
  token = async () => "access-token";
  failStart = false;
  failCallback = false;
  failSignOut = false;
  signIns = [];
  requests = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (url, init) => {
    requests.push({
      url: String(url),
      authorization: new Headers(init?.headers).get("Authorization"),
    });
    const { action } = JSON.parse(String(init?.body));
    return Response.json({
      resultJson: JSON.stringify(
        action === "identity.list"
          ? {
              Actor: "alice",
              Users: [{ ID: "alice" }],
              Workspaces: [{ ID: "w", Name: "Default" }],
              Permissions: { w: ["view", "use", "manage", "manage_keys"] },
            }
          : [],
      ),
    });
  });
});

afterEach(() => {
  cleanup();
  window.sessionStorage.clear();
  window.localStorage.clear();
  window.history.replaceState(null, "", "/");
  rs.restoreAllMocks();
});

async function openIn(lang: string, path = "/") {
  const initial = await loadInitialLanguage([lang]);
  open(path, (app) => (
    <LanguageProvider initial={initial}>{app}</LanguageProvider>
  ));
}

function open(path = "/", wrap: (app: ReactNode) => ReactNode = (app) => app) {
  window.history.replaceState(null, "", path);
  render(
    wrap(
      <LogtoProvider
        config={{ endpoint: "https://logto.test", appId: "app" }}
        LogtoClientClass={
          FakeLogtoClient as unknown as NonNullable<
            Parameters<typeof LogtoProvider>[0]["LogtoClientClass"]
          >
        }
      >
        <LogtoBridge>
          <Console config={CONFIG} />
        </LogtoBridge>
      </LogtoProvider>,
    ),
  );
}

function pendingRedirect() {
  window.sessionStorage.setItem(
    SESSION_KEY,
    JSON.stringify({
      redirectUri: window.location.origin + "/callback",
      codeVerifier: "fixture",
      state: "fixture",
    }),
  );
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

test("installation freshness follows the list reply across a failed refresh and retry", async () => {
  const firstUpdate = new Date("2026-12-27T08:30:00Z");
  const nextUpdate = new Date("2026-12-27T08:30:02Z");
  using clock = rs.spyOn(Date, "now").mockReturnValue(firstUpdate.getTime());
  const fetchMock = rs.mocked(globalThis.fetch);
  const fetchDirectory = fetchMock.getMockImplementation()!;
  const directoryRefreshed = deferred<void>();
  const failedList = deferred<Response>();
  const retriedList = deferred<Response>();
  let directoryReads = 0;
  let listReads = 0;
  const list = (name: string) =>
    Response.json({
      installations: [{ installationId: "fixture-installation", name }],
    });
  fetchMock.mockImplementation(async (url, init) => {
    if (String(url).endsWith("/ListInstallations")) {
      listReads += 1;
      if (listReads === 2) return failedList.promise;
      if (listReads === 3) return retriedList.promise;
      return list("Previous installation");
    }
    const response = await fetchDirectory(url, init);
    if (++directoryReads === 2) directoryRefreshed.resolve();
    return response;
  });

  open("/#!/installations");
  await screen.findByText("Previous installation");
  const refresh = screen.getByRole<HTMLButtonElement>("button", {
    name: "Refresh",
  });
  const status = () => screen.getByRole("status");
  const timestamp = () =>
    status().querySelector("time")?.getAttribute("datetime");
  expect(timestamp()).toBe(firstUpdate.toISOString());

  clock.mockReturnValue(nextUpdate.getTime());
  fireEvent.click(refresh);
  await act(() => directoryRefreshed.promise);
  await waitFor(() => expect(listReads).toBe(2));
  expect(status().textContent).toContain("Refreshing");
  expect(timestamp()).toBe(firstUpdate.toISOString());
  expect(refresh.disabled).toBe(true);
  expect(screen.getByText("Previous installation")).toBeTruthy();

  failedList.resolve(Response.json({ code: "internal" }, { status: 500 }));
  await screen.findByRole("alert");
  expect(status().textContent).toContain("Stale");
  expect(timestamp()).toBe(firstUpdate.toISOString());
  expect(refresh.disabled).toBe(false);
  expect(screen.getByText("Previous installation")).toBeTruthy();

  fireEvent.click(refresh);
  await waitFor(() => expect(listReads).toBe(3));
  expect(status().textContent).toContain("Refreshing");
  expect(timestamp()).toBe(firstUpdate.toISOString());
  retriedList.resolve(list("Current installation"));
  await screen.findByText("Current installation");
  expect(timestamp()).toBe(nextUpdate.toISOString());
  expect(status().textContent).not.toMatch(/Refreshing|Stale/);
  expect(refresh.disabled).toBe(false);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText("Previous installation")).toBeNull();
});

test("the embedded workspace uses the host session and organization", async () => {
  render(
    <GatewayCloud
      organizationId="studio"
      origin={CONFIG.apiOrigin}
      token={async () => "host-token"}
      lang="en"
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );
  await screen.findByText("https://api.example/v1");
  expect(signIns).toHaveLength(0);
  expect(requests.length).toBeGreaterThan(0);
  for (const [, init] of rs.mocked(globalThis.fetch).mock.calls) {
    const headers = new Headers(init?.headers);
    expect(headers.get("Authorization")).toBe("Bearer host-token");
    expect(headers.get("Delino-Organization-Id")).toBe("studio");
  }
});

test("the embedded workspace omits the topbar and bridges mobile navigation events", async () => {
  // The embedded stylesheet and the workspace must see the same mobile viewport.
  const { happyDOM: viewport } = window as typeof window &
    Pick<import("happy-dom").Window, "happyDOM">;
  const width = window.innerWidth;
  viewport.setViewport({ width: 390 });
  const registerStates: boolean[] = [];
  const drawerStates: boolean[] = [];
  const onRegister = (event: Event) =>
    registerStates.push(
      (event as CustomEvent<{ active: boolean }>).detail.active,
    );
  const onState = (event: Event) =>
    drawerStates.push((event as CustomEvent<{ open: boolean }>).detail.open);
  window.addEventListener("delino:mobile-nav-register", onRegister);
  window.addEventListener("delino:mobile-nav-state", onState);

  try {
    const { unmount } = render(
      <GatewayCloud
        organizationId="studio"
        origin={CONFIG.apiOrigin}
        token={async () => "host-token"}
        lang="en"
        onReset={rs.fn()}
        onSignOut={rs.fn()}
      />,
    );
    await screen.findByText("https://api.example/v1");
    expect(screen.queryByRole("banner")).toBeNull();
    const bar = document.querySelector(".gw-embedded-bar") as HTMLElement;
    expect(bar).toBeTruthy();
    expect(registerStates).toEqual([true]);

    // Without a host bridge ready, users can open the navigation drawer locally.
    const localTrigger = within(bar).getByRole("button", {
      name: "Delino Gateway console",
    });
    fireEvent.click(localTrigger);
    expect(screen.getByRole("dialog", { name: "Workspace" })).toBeTruthy();
    expect(drawerStates.at(-1)).toBe(true);
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
    expect(drawerStates.at(-1)).toBe(false);

    // Once the host announces readiness, the local trigger hides and host toggle works.
    act(() => {
      window.dispatchEvent(new CustomEvent("delino:mobile-nav-host-ready"));
    });
    expect(
      within(bar).queryByRole("button", { name: "Delino Gateway console" }),
    ).toBeNull();

    act(() => {
      window.dispatchEvent(new CustomEvent("delino:mobile-nav-toggle"));
    });
    const drawer = screen.getByRole("dialog", { name: "Workspace" });
    expect(drawerStates.at(-1)).toBe(true);
    expect(within(drawer).getByText("Administration")).toBeTruthy();

    fireEvent.click(within(drawer).getByRole("button", { name: "Providers" }));
    expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
    expect(drawerStates.at(-1)).toBe(false);

    unmount();
    expect(registerStates.at(-1)).toBe(false);
  } finally {
    window.removeEventListener("delino:mobile-nav-register", onRegister);
    window.removeEventListener("delino:mobile-nav-state", onState);
    viewport.setViewport({ width });
  }
});

test("a signed-in user gets the console with an authorized request", async () => {
  open();
  await screen.findByText("https://api.example/v1");
  expect(screen.getByText("Cloud")).toBeTruthy();
  const nav = screen.getByRole("navigation", { name: "Workspace" });
  expect(
    within(nav)
      .getAllByRole("button")
      .map((item) => item.textContent),
  ).toEqual([
    "Overview",
    "Providers",
    "Provider keys",
    "Accounts",
    "Models",
    "Aliases",
    "Virtual keys",
    "Policies",
    "Usage",
    "Requests",
    "Access",
    "Installations",
  ]);
  expect(requests[0]).toEqual({
    url: "https://api.example/delino.gateway.v1.ManagementService/Execute",
    authorization: "Bearer access-token",
  });
});

test("a signed-out visit starts sign-in and keeps the requested page", async () => {
  authenticated = false;
  open("/#!/usage/records");
  await waitFor(() =>
    expect(signIns).toEqual([window.location.origin + "/callback"]),
  );
  expect(requests).toEqual([]);
  cleanup();

  pendingRedirect();
  open("/callback?code=fixture&state=fixture");
  await screen.findByRole("heading", { name: "Usage" });
  expect(window.location.pathname + window.location.hash).toBe(
    "/#!/usage/records",
  );
  expect(window.location.search).toBe("");
});

test("a retry after a failed callback keeps the requested page", async () => {
  authenticated = false;
  open("/#!/usage/records");
  await waitFor(() => expect(signIns).toHaveLength(1));
  cleanup();

  failCallback = true;
  pendingRedirect();
  open("/callback?code=fixture&state=fixture");
  await screen.findByRole("alert");
  // The first retry cannot start, the second one does.
  failStart = true;
  fireEvent.click(screen.getByRole("button", { name: "Sign in with Delino" }));
  await waitFor(() => expect(signIns).toHaveLength(2));
  await screen.findByText("Could not start sign-in", { exact: false });
  failStart = false;
  fireEvent.click(screen.getByRole("button", { name: "Sign in with Delino" }));
  await waitFor(() => expect(signIns).toHaveLength(3));
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBe(
    "#!/usage/records",
  );
  cleanup();

  failCallback = false;
  pendingRedirect();
  open("/callback?code=fixture&state=fixture");
  await screen.findByRole("heading", { name: "Usage" });
  expect(window.location.pathname + window.location.hash).toBe(
    "/#!/usage/records",
  );
  expect(window.location.search).toBe("");
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull();
});

test("a fresh sign-in replaces or discards the saved destination", async () => {
  authenticated = false;
  window.sessionStorage.setItem(DESTINATION_KEY, "#!/usage/records");
  open("/#!/providers");
  await waitFor(() => expect(signIns).toHaveLength(1));
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBe("#!/providers");
  cleanup();

  failStart = true;
  open("/#!/models");
  await screen.findByText("Could not start sign-in", { exact: false });
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull();
});

test("a failed sign-in start offers a retry", async () => {
  authenticated = false;
  failStart = true;
  open();
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Could not start sign-in",
  );
  fireEvent.click(screen.getByRole("button", { name: "Sign in with Delino" }));
  await waitFor(() => expect(signIns).toHaveLength(2));
});

test.each(["failed", "unreadable"])(
  "a %s callback offers a new sign-in",
  async (kind) => {
    authenticated = false;
    failCallback = true;
    if (kind === "failed") pendingRedirect();
    else window.sessionStorage.setItem(SESSION_KEY, "not json");
    open("/callback?code=fixture&state=fixture");
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Could not complete sign-in",
    );
    expect(
      screen.getByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
  },
);

test("an ended session returns to sign-in, a refresh outage does not", async () => {
  token = async () => {
    throw new TypeError("offline");
  };
  open();
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Check your connection",
  );
  expect(screen.getByRole("navigation", { name: "Workspace" })).toBeTruthy();

  token = async () => {
    throw new Error("invalid_grant");
  };
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByRole("heading", {
    name: "Sign in to Delino Gateway Cloud",
  });
  expect(screen.getByRole("alert").textContent).toContain("session ended");
  expect(requests).toEqual([]);
});

test.each(["token", "server"])(
  "an ended session on Installations opens sign-in (%s)",
  async (source) => {
    let ended = false;
    const api = rs.mocked(globalThis.fetch).getMockImplementation()!;
    rs.mocked(globalThis.fetch).mockImplementation(async (url, init) => {
      if (!String(url).includes("CloudService")) return api(url, init);
      return ended
        ? Response.json({ code: "unauthenticated" }, { status: 401 })
        : Response.json({});
    });
    open("/#!/installations");
    await screen.findByText("No installations yet");
    if (source === "token") {
      token = async () => {
        throw new Error("invalid_grant");
      };
    }
    ended = true;
    fireEvent.click(
      screen.getByRole("button", { name: "Register installation" }),
    );
    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: "edge" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Register" }));
    await screen.findByRole("button", { name: "Sign in with Delino" });
    expect(screen.getByRole("alert").textContent).toContain("session ended");
  },
);

test("a failed shared sign-out stays visible and offers a retry", async () => {
  failSignOut = true;
  open();
  await screen.findByText("https://api.example/v1");
  fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
  await screen.findByRole("button", { name: "Try signing out again" });
  expect(screen.queryByRole("navigation")).toBeNull();
});

test("the history cache keeps no console content", async () => {
  open();
  await screen.findByText("https://api.example/v1");
  act(() => void window.dispatchEvent(new Event("pagehide")));
  expect(document.querySelector("#shell")).toBeNull();
  act(
    () =>
      void window.dispatchEvent(
        Object.assign(new Event("pageshow"), { persisted: true }),
      ),
  );
  await screen.findByText("https://api.example/v1");
});

test("a build without a Logto registration explains itself", async () => {
  render(<App config={{ ...CONFIG, logto: undefined }} />);
  expect(screen.getByRole("alert").textContent).toContain("not configured");
  expect(
    screen.queryByRole("button", { name: "Sign in with Delino" }),
  ).toBeNull();
});

test.each([["ko", consoleKorean] as const, ["ja", consoleJapanese] as const])(
  "the Overview endpoint comment follows a stored %s selection after reload",
  async (lang, catalog) => {
    window.localStorage.clear();
    window.localStorage.setItem(
      "delino.language.selection",
      JSON.stringify({ lang, generation: 1 }),
    );
    const initial = await loadInitialLanguage();
    open("/", (app) => (
      <LanguageProvider initial={initial}>{app}</LanguageProvider>
    ));
    const comment = catalog["overview.useAnyConfiguredAliasAsModel"];
    expect(comment).not.toBe("Use any configured alias as the model");
    await waitFor(() =>
      expect(document.querySelector(".code-block")?.textContent).toBe(
        `OPENAI_BASE_URL=https://api.example/v1\nOPENAI_API_KEY=<your-virtual-key>\n# ${comment}`,
      ),
    );
    expect(
      screen.getByRole("heading", {
        level: 1,
        name: catalog["overview.overview"],
      }),
    ).toBeTruthy();
  },
);

test("one language menu translates this app and the embedded console", async () => {
  const api = rs.mocked(globalThis.fetch).getMockImplementation()!;
  rs.mocked(globalThis.fetch).mockImplementation(async (url, init) =>
    String(url).includes("CloudService") ? Response.json({}) : api(url, init),
  );
  await openIn("en", "/#!/installations");
  await screen.findByText("No installations yet");
  fireEvent.change(screen.getByRole("combobox", { name: "Language" }), {
    target: { value: "ko" },
  });
  expect(await screen.findByText(korean["cloud.noInstallations"])).toBeTruthy();
  expect(
    screen.getByRole("heading", {
      level: 1,
      name: consoleKorean["page.installations"],
    }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", { name: consoleKorean["page.virtualKeys"] }),
  ).toBeTruthy();
  expect(
    JSON.parse(window.localStorage.getItem("delino.language.selection")!).lang,
  ).toBe("ko");
});

test("a failed form explains itself in the language that is selected later", async () => {
  const api = rs.mocked(globalThis.fetch).getMockImplementation()!;
  rs.mocked(globalThis.fetch).mockImplementation(async (url, init) =>
    String(url).includes("RegisterInstallation")
      ? Response.json({ code: "permission_denied" }, { status: 403 })
      : String(url).includes("CloudService")
        ? Response.json({})
        : api(url, init),
  );
  await openIn("en", "/#!/installations");
  await screen.findByText("No installations yet");
  fireEvent.click(
    screen.getByRole("button", { name: "Register installation" }),
  );
  fireEvent.change(screen.getByLabelText("Name"), {
    target: { value: "edge" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Register" }));
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Access denied",
  );
  fireEvent.change(screen.getByRole("combobox", { name: "Language" }), {
    target: { value: "ko" },
  });
  await screen.findByText(korean["cloud.accessDenied"]);
  expect(
    screen.getByLabelText<HTMLInputElement>(consoleKorean["common.name"]).value,
  ).toBe("edge");
});

test("the sign-in screen follows the selected language", async () => {
  authenticated = false;
  failStart = true;
  await openIn("ko");
  expect((await screen.findByRole("alert")).textContent).toBe(
    korean["cloud.signInNotStarted"],
  );
  await waitFor(() =>
    expect(document.title).toBe(korean["cloud.signInDocumentTitle"]),
  );
  fireEvent.change(
    screen.getByRole("combobox", { name: consoleKorean["common.language"] }),
    { target: { value: "en" } },
  );
  expect(
    await screen.findByRole("heading", {
      name: "Sign in to Delino Gateway Cloud",
    }),
  ).toBeTruthy();
  await waitFor(() =>
    expect(document.title).toBe("Sign in · Delino Gateway Cloud"),
  );
});
