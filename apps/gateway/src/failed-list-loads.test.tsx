// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { source } from "./i18n";
import { LanguageProvider } from "./language";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  window.localStorage.clear();
  rs.restoreAllMocks();
});

/**
 * Signs in as an owner on `route` and returns the requests for `action`.
 * An `Error` reply fails the request, and a `Response` or `Promise` reply is
 * returned directly so the test can keep a request pending. A function reply
 * receives the request input. Each entry of `later` answers one later
 * request, and the last reply repeats.
 */
function openConsole(
  route: string,
  action: string,
  reply: unknown,
  ...later: unknown[]
) {
  const replies = [reply, ...later];
  const requests: Values[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      InstallationOwner: true,
      Users: [{ ID: "owner", Email: "owner@example.org" }],
      Organizations: [],
      Teams: [],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Services: [],
      Bindings: [],
      Permissions: { w: ["manage_keys", "manage", "view"] },
    },
    "config.get": {},
    "provider.list": [],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const request = JSON.parse(String(options?.body));
    if (request.action !== action) {
      return Response.json({
        resultJson: JSON.stringify(results[request.action] ?? null),
      });
    }
    requests.push(JSON.parse(request.inputJson));
    const chosen = replies.length > 1 ? replies.shift() : replies[0];
    const result =
      typeof chosen === "function"
        ? chosen(requests[requests.length - 1]!)
        : chosen;
    if (result instanceof Promise) return result;
    if (result instanceof Response) return result.clone();
    if (result instanceof Error) {
      return Response.json({ code: "internal" }, { status: 500 });
    }
    return Response.json({ resultJson: JSON.stringify(result ?? null) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/" + route);
  render(
    <LanguageProvider initial={{ lang: "en", messages: source }}>
      <Console />
    </LanguageProvider>,
  );
  return requests;
}

const lists = [
  {
    action: "config.history",
    route: "configuration/history",
    empty: "No revisions recorded yet",
    rows: [{ Version: 7 }],
    row: "v7",
  },
  {
    action: "session.list",
    route: "access/sessions",
    empty: "No active sessions.",
    rows: [{ ID: "session-other" }],
    row: "session-other",
  },
  {
    action: "budget.alerts",
    route: "health/budgets",
    empty: "No budget alerts triggered",
    rows: [{ Kind: "unverified" }],
    row: "unverified",
  },
  {
    action: "audit.list",
    route: "health/audit",
    empty: "No audit entries",
    rows: [{ ID: "audit-other" }],
    row: "audit-other",
  },
  {
    action: "catalog.search",
    route: "providers/presets",
    empty: "No matching provider presets found.",
    rows: [{ ID: "preset-other", Name: "Other preset" }],
    row: "Other preset",
  },
];

for (const { action, route, empty, rows, row } of lists) {
  test(`a failed ${action} load is not shown as an empty list`, async () => {
    openConsole(route, action, new Error("failed"));
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Request failed.",
    );
    expect(screen.queryByText(empty)).toBeNull();
  });

  test(`an empty ${action} result shows the empty state`, async () => {
    openConsole(route, action, []);
    expect(await screen.findByText(empty)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  test(`${action} rows still render`, async () => {
    openConsole(route, action, rows);
    expect(await screen.findByText(row)).toBeTruthy();
    expect(screen.queryByText(empty)).toBeNull();
  });
}

const selectTab = (name: string) =>
  fireEvent.click(screen.getByRole("tab", { name }));

for (const [action, route, tab, empty] of [
  [
    "budget.alerts",
    "health/budgets",
    "Budget alerts",
    "No budget alerts triggered",
  ],
  ["audit.list", "health/audit", "Audit log", "No audit entries"],
]) {
  test(`a later successful ${action} load clears the failure`, async () => {
    openConsole(route, action, new Error("failed"), []);
    await screen.findByRole("alert");
    expect(screen.queryByText("0 events")).toBeNull();

    selectTab("Service health");
    selectTab(tab);

    expect(await screen.findByText(empty)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });
}

const searchPresets = () =>
  fireEvent.click(screen.getByRole("button", { name: "Find presets" }));
const noPresets = "No matching provider presets found.";

test("a failed preset search hides the earlier empty statement", async () => {
  openConsole(
    "providers/presets",
    "catalog.search",
    [],
    new Error("failed"),
    [],
  );
  await screen.findByText(noPresets);

  searchPresets();
  await screen.findByRole("alert");
  expect(screen.queryByText(noPresets)).toBeNull();

  searchPresets();
  expect(await screen.findByText(noPresets)).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a preset search error follows the selected language through Refresh and retry", async () => {
  const requests = openConsole(
    "providers/presets",
    "catalog.search",
    Response.json(
      { code: "unavailable", message: "Private server message" },
      { status: 503, headers: { "X-Request-ID": "preset-request-id" } },
    ),
    Response.json(
      { code: "unavailable" },
      { status: 503, headers: { "X-Request-ID": "preset-retry-id" } },
    ),
  );
  expect((await screen.findByRole("alert")).textContent).toBe(
    "Could not verify the result. Check your connection and the current state before retrying. Request ID preset-request-id",
  );

  fireEvent.change(screen.getByRole("combobox", { name: "Language" }), {
    target: { value: "ko" },
  });
  await screen.findByRole("heading", { name: "제공업체" });

  const reason =
    "결과를 확인하지 못했습니다. 다시 시도하기 전에 연결 상태와 현재 상태를 확인해 주세요.";
  expect(screen.getByRole("alert").textContent).toBe(
    `${reason} 요청 ID preset-request-id`,
  );

  const fetched = rs.mocked(globalThis.fetch);
  const beforeRefresh = fetched.mock.calls.length;
  fireEvent.click(screen.getByRole("button", { name: "새로고침" }));
  await screen.findByText(`${reason} 요청 ID preset-retry-id`);
  expect(
    fetched.mock.calls
      .slice(beforeRefresh)
      .map(([, options]) => JSON.parse(String(options?.body)).action),
  ).toEqual(["identity.list", "provider.list", "catalog.search"]);
  expect(requests).toEqual([{}, {}]);

  fireEvent.click(screen.getByRole("button", { name: "프리셋 찾기" }));
  await waitFor(() => expect(requests).toEqual([{}, {}, {}]));
  expect(screen.getByRole("alert").textContent).toBe(
    `${reason} 요청 ID preset-retry-id`,
  );
});

test("Refresh and reopening the Preset catalog reload the visible presets after an offline search", async () => {
  const preset = {
    BaseURL: "https://bravo.invalid/v1",
    RequiresKey: true,
    Operations: ["/chat/completions"],
  };
  const bravo = { ...preset, ID: "bravo", Name: "Bravo" };
  let offline = false;
  const requests = openConsole(
    "providers/presets",
    "catalog.search",
    (request: Values) => {
      if (offline) return new Error("offline");
      return request.Query === "bravo" ? [bravo] : [];
    },
  );
  await screen.findByText(noPresets);
  const input = screen.getByRole("searchbox", {
    name: "Search provider presets",
  }) as HTMLInputElement;

  fireEvent.change(input, { target: { value: "bravo" } });
  searchPresets();
  expect(await screen.findByText("Bravo")).toBeTruthy();
  await waitFor(() => expect(requests).toEqual([{}, { Query: "bravo" }]));

  offline = true;
  searchPresets();
  await screen.findByRole("alert");
  expect(screen.queryByText("Bravo")).toBeNull();
  expect(input.value).toBe("bravo");
  expect(requests).toEqual([{}, { Query: "bravo" }, { Query: "bravo" }]);

  offline = false;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(requests).toEqual([
      {},
      { Query: "bravo" },
      { Query: "bravo" },
      { Query: "bravo" },
    ]),
  );
  expect(await screen.findByText("Bravo")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(input.value).toBe("bravo");

  selectTab("Configured (0)");
  selectTab("Preset catalog");
  await waitFor(() =>
    expect(requests).toEqual([
      {},
      { Query: "bravo" },
      { Query: "bravo" },
      { Query: "bravo" },
      { Query: "bravo" },
    ]),
  );
  expect(await screen.findByText("Bravo")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();

  searchPresets();
  await waitFor(() => expect(requests).toHaveLength(6));
  expect(requests[5]).toEqual({ Query: "bravo" });
  expect(await screen.findByText("Bravo")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a failed preset search clears previous matches and allows a retry", async () => {
  const preset = {
    BaseURL: "https://example.org/v1",
    RequiresKey: true,
    Operations: ["/chat/completions"],
  };
  const requests = openConsole(
    "providers/presets",
    "catalog.search",
    [{ ...preset, ID: "first", Name: "First" }],
    new Error("failed"),
    [{ ...preset, ID: "second", Name: "Second" }],
  );
  expect(await screen.findByText("First")).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Use preset for First" }),
  ).toBeTruthy();

  const input = screen.getByRole("searchbox", {
    name: "Search provider presets",
  }) as HTMLInputElement;
  fireEvent.change(input, { target: { value: "second" } });
  searchPresets();
  await screen.findByRole("alert");
  expect(screen.queryByText("First")).toBeNull();
  expect(screen.queryByRole("button", { name: /^Use preset/ })).toBeNull();
  expect(screen.queryByText(noPresets)).toBeNull();
  expect(input.value).toBe("second");

  searchPresets();
  expect(await screen.findByText("Second")).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Use preset for Second" }),
  ).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(requests).toEqual([{}, { Query: "second" }, { Query: "second" }]);
});

test("a pending preset search hides earlier matches until the new search settles", async () => {
  const preset = {
    BaseURL: "https://alpha.invalid/v1",
    RequiresKey: true,
    Operations: ["/chat/completions"],
  };
  let answerBeta = (_: Response) => {};
  const betaReply = new Promise<Response>((resolve) => {
    answerBeta = resolve;
  });
  const requests = openConsole(
    "providers/presets",
    "catalog.search",
    [
      { ...preset, ID: "alpha", Name: "Alpha" },
      { ID: "manual", Name: "Manual" },
    ],
    betaReply,
    [],
  );
  expect(await screen.findByText("Alpha")).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Use preset for Alpha" }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Set up manually for Manual" }),
  ).toBeTruthy();

  const input = screen.getByRole("searchbox", {
    name: "Search provider presets",
  }) as HTMLInputElement;
  fireEvent.change(input, { target: { value: "beta" } });
  searchPresets();
  expect(
    screen
      .getByRole("button", { name: "Find presets" })
      .getAttribute("aria-disabled"),
  ).toBe("true");
  const presetPanel = screen
    .getByRole("heading", { name: "Provider presets" })
    .closest("article")!;
  expect(within(presetPanel).getByRole("status").textContent).toBe(
    "Searching…",
  );
  expect(screen.queryByText("Alpha")).toBeNull();
  expect(screen.queryByText("Manual")).toBeNull();
  expect(screen.queryByRole("button", { name: /^Use preset/ })).toBeNull();
  expect(screen.queryByRole("button", { name: /^Set up manually/ })).toBeNull();
  expect(screen.queryByText(noPresets)).toBeNull();

  await act(async () => {
    answerBeta(
      Response.json(
        { code: "internal", message: "Private server message" },
        { status: 500, headers: { "X-Request-ID": "preset-beta" } },
      ),
    );
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(screen.getByRole("alert").textContent).toBe(
    "Request failed. Check its status before retrying. Request ID preset-beta",
  );
  expect(screen.queryByText("Alpha")).toBeNull();
  expect(screen.queryByRole("button", { name: /^Use preset/ })).toBeNull();
  expect(input.value).toBe("beta");
  expect(requests).toEqual([{}, { Query: "beta" }]);

  searchPresets();
  expect(await screen.findByText(noPresets)).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(requests).toEqual([{}, { Query: "beta" }, { Query: "beta" }]);
});

test("reopening the Preset catalog retries a failed search with the visible query", async () => {
  const alpha = { ID: "alpha", Name: "Alpha" };
  const beta = { ID: "beta", Name: "Beta" };
  let initialFailed = false;
  let betaFailed = false;
  const requests = openConsole(
    "providers/presets",
    "catalog.search",
    (request: Values) => {
      if (request.Query === undefined) {
        if (!initialFailed) {
          initialFailed = true;
          return new Error("initial failure");
        }
        return [alpha, beta];
      }
      if (request.Query === "beta") {
        if (!betaFailed) {
          betaFailed = true;
          return new Error("beta failure");
        }
        return [beta];
      }
      return [];
    },
  );
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Request failed.",
  );

  fireEvent.change(
    screen.getByRole("searchbox", { name: "Search provider presets" }),
    { target: { value: "beta" } },
  );
  searchPresets();
  await waitFor(() =>
    expect(screen.getByRole("button", { name: "Find presets" })).toBeTruthy(),
  );
  expect(screen.getByRole("alert").textContent).toContain("Request failed.");
  expect(requests).toEqual([{}, { Query: "beta" }]);

  selectTab("Configured (0)");
  selectTab("Preset catalog");
  await waitFor(() =>
    expect(requests).toEqual([{}, { Query: "beta" }, { Query: "beta" }]),
  );
  expect(await screen.findByText("Beta")).toBeTruthy();
  expect(screen.queryByText("Alpha")).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  const input = screen.getByRole("searchbox", {
    name: "Search provider presets",
  }) as HTMLInputElement;
  expect(input.value).toBe("beta");
  await waitFor(() =>
    expect(screen.getByRole("button", { name: "Find presets" })).toBeTruthy(),
  );

  fireEvent.submit(input.closest("form")!);
  await waitFor(() =>
    expect(requests).toEqual([
      {},
      { Query: "beta" },
      { Query: "beta" },
      { Query: "beta" },
    ]),
  );
  expect(await screen.findByText("Beta")).toBeTruthy();
  expect(screen.queryByText("Alpha")).toBeNull();
});
