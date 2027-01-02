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
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const directory = {
  Actor: "owner",
  InstallationOwner: true,
  Users: [{ ID: "owner", Email: "owner@example.org" }],
  Organizations: [],
  Teams: [],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Services: [],
  Bindings: [],
  Permissions: { w: ["manage_keys", "manage", "view", "use"] },
};

const zero = "0001-01-01T00:00:00Z";
const now = "2026-12-01T00:00:00Z";

type Reply = (input: Values) => unknown;

/** Answers management actions from `replies`; a promise holds the reply. */
function mockGateway(replies: Record<string, Reply>) {
  const calls: { action: string; input: Values }[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson);
    calls.push({ action, input });
    const reply =
      action === "identity.list"
        ? directory
        : action === "usage.get"
          ? {}
          : await replies[action]?.(input);
    if (reply instanceof Error) {
      return Response.json({ code: "internal" }, { status: 500 });
    }
    return Response.json({ resultJson: JSON.stringify(reply ?? null) });
  });
  return calls;
}

/** Holds each reply until the test settles it, one entry per record ID. */
function held(key: "ID" | "RunID") {
  const waiting = new Map<string, (value: unknown) => void>();
  return {
    reply: (input: Values) =>
      new Promise((resolve) => waiting.set(String(input[key]), resolve)),
    async settle(id: string, value: unknown) {
      await waitFor(() => expect(waiting.has(id)).toBe(true));
      // The console reads the reply before the timer fires, and act renders
      // the result before it returns. A timer alone can fire before React
      // renders.
      await act(async () => {
        waiting.get(id)!(value);
        waiting.delete(id);
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
    },
  };
}

async function open(page: "requests" | "agent-runs") {
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/" + page);
  render(<Console />);
  await screen.findByRole("table");
}

function panel() {
  return document.querySelector<HTMLElement>(".inspector-panel")!;
}

function select(id: string) {
  fireEvent.click(screen.getByRole("button", { name: "Inspect " + id }));
}

function selectedRow() {
  return document.querySelector(".row-selected")?.textContent ?? "";
}

function dialog() {
  return within(screen.getByRole("dialog"));
}

async function refresh(calls: { action: string }[], action: string) {
  const fetched = () => calls.filter((c) => c.action === action).length;
  const before = fetched();
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(fetched()).toBe(before + 1));
  await screen.findByText(/^Updated /);
}

function request(id: string, patch: Values = {}) {
  return {
    ID: id,
    Status: "200",
    Alias: "alias-" + id,
    Key: "key-" + id,
    MicroUSD: 0,
    Unsettled: true,
    ReconciliationEligible: true,
    DurationMS: 5,
    Attempts: [{ Provider: "provider-" + id, Model: "m", Status: 200 }],
    ...patch,
  };
}

function run(id: string, patch: Values = {}) {
  return {
    ID: id,
    ParentID: "",
    KeyID: "key",
    StartedAt: now,
    StoppedAt: zero,
    ConfirmedAt: zero,
    ...patch,
  };
}

function trace(item: Values, patch: Values = {}) {
  return {
    Runs: [item],
    Timeline: [],
    Tools: [
      {
        RunID: item.ID,
        RequestID: "req-" + item.ID,
        CallID: "call",
        Name: "call-" + item.ID,
        Rule: "",
        Outcome: "success",
        DurationMS: 5,
        At: now,
      },
    ],
    Usage: {},
    ...patch,
  };
}

test("a late request reply cannot replace the last selected request", async () => {
  const detail = held("ID");
  const rows = [request("req-x"), request("req-a"), request("req-b")];
  mockGateway({ "request.list": () => rows, "request.get": detail.reply });
  await open("requests");

  select("req-a");
  select("req-b");
  expect(selectedRow()).toContain("req-b");

  // The superseded reply leaves the newer request loading.
  await detail.settle("req-a", request("req-a"));
  expect(panel().textContent).toContain("Loading request trace…");

  select("req-a");
  select("req-b");
  await detail.settle("req-b", request("req-b"));
  await detail.settle("req-a", request("req-a"));
  expect(panel().textContent).toContain("Request trace · req-b");
  expect(panel().textContent).toContain("provider-req-b");
  expect(panel().textContent).not.toContain("req-a");
  expect(selectedRow()).toContain("req-b");
  fireEvent.click(screen.getByRole("button", { name: "Settle charge" }));
  expect(dialog().getByLabelText<HTMLInputElement>("Request ID").value).toBe(
    "req-b",
  );
});

test("a failed request attempt shows its upstream failure code with status and routing reason", async () => {
  mockGateway({
    "request.list": () => [
      request("req-failed", {
        Attempts: [
          {
            Provider: "provider",
            Model: "m",
            Status: 429,
            Code: "rate_limit",
            Reason: "eligible",
            Key: "provider-key",
          },
        ],
      }),
    ],
    "request.get": () =>
      request("req-failed", {
        Attempts: [
          {
            Provider: "provider",
            Model: "m",
            Status: 429,
            Code: "rate_limit",
            Reason: "eligible",
            Key: "provider-key",
          },
        ],
      }),
  });
  await open("requests");
  select("req-failed");

  await screen.findByText("Request trace · req-failed");
  const attemptText = panel().querySelector(".attempt-box")?.textContent;
  expect(attemptText).toContain("429");
  expect(attemptText).toContain("rate_limit");
  expect(attemptText).toContain("eligible");
});

test("a successful Realtime upgrade shows its attempt with success styling", async () => {
  const completed = request("req-realtime", {
    Status: "completed",
    Unsettled: false,
    Attempts: [
      {
        Provider: "provider",
        Model: "realtime-model",
        Status: 101,
        Code: "",
      },
    ],
  });
  mockGateway({
    "request.list": () => [completed],
    "request.get": () => completed,
  });
  await open("requests");
  select("req-realtime");

  await screen.findByText("Request trace · req-realtime");
  const attempt = panel().querySelector<HTMLElement>(".attempt-box")!;
  expect(attempt.className).toBe("attempt-box attempt-ok");
  const badge = within(attempt).getByText("101");
  expect(badge.className).toBe("badge badge-success");
});

test("a newer trace updates the request row and status filters", async () => {
  const running = request("req-1", {
    Status: "running",
    DurationMS: 0,
    Unsettled: false,
    ReconciliationEligible: false,
    Attempts: [],
  });
  const failed = request("req-1", {
    Status: "503",
    DurationMS: 80,
    Unsettled: false,
    ReconciliationEligible: false,
    Attempts: [
      {
        Provider: "provider-req-1",
        Model: "m",
        Status: 503,
        DurationMS: 80,
      },
    ],
  });
  let listed = running;
  const calls = mockGateway({
    "request.list": () => [listed],
    "request.get": () => failed,
  });
  await open("requests");

  const row = () =>
    screen.getByRole("button", { name: "Inspect req-1" }).closest("tr")!;
  expect(within(row()).getByText("running")).toBeTruthy();
  expect(within(row()).getByText("0 ms")).toBeTruthy();

  select("req-1");
  await screen.findByText("Request trace · req-1");
  expect(within(panel()).getAllByText("503").length).toBeGreaterThan(0);
  expect(within(panel()).getByText("Total 80 ms")).toBeTruthy();
  expect(within(row()).getByText("503")).toBeTruthy();
  expect(within(row()).getByText("80 ms")).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Failed" }));
  expect(screen.getByRole("button", { name: "Inspect req-1" })).toBeTruthy();
  expect(selectedRow()).toContain("req-1");
  expect(screen.queryByText("No matching requests")).toBeNull();

  listed = failed;
  await refresh(calls, "request.list");
  expect(within(row()).getByText("503")).toBeTruthy();
  expect(within(row()).getByText("80 ms")).toBeTruthy();
  expect(selectedRow()).toContain("req-1");
});

test("a reconciled trace outcome stays when another request is selected", async () => {
  const running = request("req-a", {
    Status: "running",
    DurationMS: 0,
    Unsettled: false,
    ReconciliationEligible: false,
    Attempts: [],
  });
  const failed = request("req-a", {
    Status: "503",
    DurationMS: 80,
    Unsettled: false,
    ReconciliationEligible: false,
    Attempts: [
      {
        Provider: "provider-req-a",
        Model: "m",
        Status: 503,
        DurationMS: 80,
      },
    ],
  });
  const ok = request("req-b", {
    Unsettled: false,
    ReconciliationEligible: false,
  });
  const calls = mockGateway({
    "request.list": () => [running, ok],
    "request.get": (input) => (String(input.ID) === "req-a" ? failed : ok),
  });
  await open("requests");

  select("req-a");
  await screen.findByText("Request trace · req-a");
  const rowA = () =>
    screen.getByRole("button", { name: "Inspect req-a" }).closest("tr")!;
  expect(within(rowA()).getByText("503")).toBeTruthy();
  expect(within(rowA()).getByText("80 ms")).toBeTruthy();

  select("req-b");
  await screen.findByText("Request trace · req-b");
  expect(within(rowA()).getByText("503")).toBeTruthy();
  expect(within(rowA()).getByText("80 ms")).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Failed" }));
  expect(selectedRow()).toContain("req-a");
  expect(panel().textContent).toContain("Request trace · req-a");
  expect(within(rowA()).getByText("503")).toBeTruthy();
  expect(within(rowA()).getByText("80 ms")).toBeTruthy();
  expect(screen.queryByText("No matching requests")).toBeNull();
  expect(
    calls.filter(
      (call) => call.action === "request.get" && call.input.ID === "req-a",
    ),
  ).toHaveLength(1);
  expect(calls.filter((call) => call.action === "request.list")).toHaveLength(
    1,
  );
});

test("selecting a request brings its inspector into view on a compact screen", async () => {
  const rows = [request("req-a"), request("req-b")];
  mockGateway({
    "request.list": () => rows,
    "request.get": (input) => request(String(input.ID)),
  });
  const widthDescriptor = Object.getOwnPropertyDescriptor(window, "innerWidth");
  const scrollDescriptor = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    "scrollIntoView",
  );
  const scrolled: { target: HTMLElement; options: ScrollIntoViewOptions }[] =
    [];
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    value: 375,
  });
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
    configurable: true,
    value: function (this: HTMLElement, options: ScrollIntoViewOptions) {
      scrolled.push({ target: this, options });
    },
  });

  try {
    await open("requests");
    select("req-b");
    await waitFor(() =>
      expect(scrolled.some(({ target }) => target === panel())).toBe(true),
    );
    expect(scrolled.find(({ target }) => target === panel())?.options).toEqual({
      behavior: "smooth",
      block: "start",
    });
    expect(selectedRow()).toContain("req-b");
  } finally {
    if (widthDescriptor) {
      Object.defineProperty(window, "innerWidth", widthDescriptor);
    }
    if (scrollDescriptor) {
      Object.defineProperty(
        HTMLElement.prototype,
        "scrollIntoView",
        scrollDescriptor,
      );
    } else {
      Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
    }
  }
});

test("request selection is exposed on the selected table row", async () => {
  const detail = held("ID");
  mockGateway({
    "request.list": () => [request("req-a"), request("req-b")],
    "request.get": detail.reply,
  });
  await open("requests");

  select("req-b");

  expect(
    screen.getByRole("row", { name: /req-b/, selected: true }),
  ).toBeTruthy();
});

test("selecting a request marks its Inspect button and announces the loaded trace", async () => {
  mockGateway({
    "request.list": () => [request("Alpha"), request("Beta"), request("Gamma")],
    "request.get": (input) => request(String(input.ID)),
  });
  await open("requests");

  select("Gamma");
  await screen.findByText("Request trace · Gamma");

  const inspectGamma = screen.getByRole("button", {
    name: "Inspect Gamma",
  });
  expect(inspectGamma.getAttribute("aria-pressed")).toBe("true");
  expect(inspectGamma.getAttribute("aria-controls")).toBe(panel().id);
  expect(
    screen
      .getByRole("button", { name: "Inspect Alpha" })
      .getAttribute("aria-pressed"),
  ).toBe("false");
  expect(
    screen.getByRole("row", { name: /Gamma/, selected: true }),
  ).toBeTruthy();

  const trace = screen.getByRole("region", { name: "Request trace · Gamma" });
  expect(trace).toBe(panel());
  expect(trace.getAttribute("aria-live")).toBe("polite");
});

test("a late successful request reply keeps the newer request error", async () => {
  const detail = held("ID");
  const rows = [request("req-a"), request("req-b")];
  mockGateway({ "request.list": () => rows, "request.get": detail.reply });
  await open("requests");

  select("req-a");
  select("req-b");
  await detail.settle("req-b", new Error("failed"));
  await detail.settle("req-a", request("req-a"));
  expect(within(panel()).getByRole("alert").textContent).toContain(
    "Request failed.",
  );
  expect(panel().textContent).not.toContain("req-a");
});

test("request filters keep the selected row and actions on a matching request", async () => {
  const completed = request("req-paid", {
    Unsettled: false,
    ReconciliationEligible: false,
  });
  const unsettled = request("req-unsettled");
  const failed = request("req-failed", {
    Status: "503",
    ReconciliationEligible: false,
  });
  mockGateway({ "request.list": () => [completed, unsettled, failed] });
  await open("requests");

  expect(panel().textContent).toContain("Request trace · req-paid");
  expect(selectedRow()).toContain("req-paid");
  expect(screen.queryByRole("button", { name: "Settle charge" })).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Failed" }));
  expect(panel().textContent).toContain("Request trace · req-failed");
  expect(selectedRow()).toContain("req-failed");
  expect(screen.queryByRole("button", { name: "Inspect req-paid" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Settle charge" })).toBeNull();

  fireEvent.change(screen.getByRole("searchbox"), {
    target: { value: "req-unsettled" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Unsettled" }));
  expect(panel().textContent).toContain("Request trace · req-unsettled");
  expect(selectedRow()).toContain("req-unsettled");
  fireEvent.click(screen.getByRole("button", { name: "Settle charge" }));
  expect(dialog().getByLabelText<HTMLInputElement>("Request ID").value).toBe(
    "req-unsettled",
  );
  fireEvent.click(dialog().getByRole("button", { name: "Close" }));

  const search = screen.getByRole<HTMLInputElement>("searchbox");
  fireEvent.change(search, { target: { value: "req-missing" } });
  expect(
    screen.getByRole("heading", { name: "No matching requests" }),
  ).toBeTruthy();
  expect(
    screen.getByText("Clear the search and status filter to see all requests."),
  ).toBeTruthy();
  expect(screen.queryByRole("table")).toBeNull();
  expect(screen.queryByRole("heading", { name: /^Request trace/ })).toBeNull();
  expect(screen.queryByRole("button", { name: "Settle charge" })).toBeNull();
  expect(screen.queryByText("No records yet")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Reset filters" }));
  expect(search.value).toBe("");
  expect(document.activeElement).toBe(search);
  expect(
    screen.getByRole("button", { name: "All" }).getAttribute("aria-pressed"),
  ).toBe("true");
  expect(panel().textContent).toContain("Request trace · req-unsettled");
  expect(selectedRow()).toContain("req-unsettled");
});

test("request filter fallback persists without fetching a trace", async () => {
  const completed = request("req-paid", { Unsettled: false });
  const failed = request("req-failed", { Status: "503", Unsettled: true });
  const calls = mockGateway({ "request.list": () => [completed, failed] });
  await open("requests");

  fireEvent.click(screen.getByRole("button", { name: "Failed" }));
  fireEvent.click(screen.getByRole("button", { name: "All" }));

  expect(panel().textContent).toContain("Request trace · req-failed");
  expect(selectedRow()).toContain("req-failed");
  expect(calls.filter((call) => call.action === "request.get")).toHaveLength(0);
  fireEvent.click(screen.getByRole("button", { name: "Settle charge" }));
  expect(dialog().getByLabelText<HTMLInputElement>("Request ID").value).toBe(
    "req-failed",
  );
});

test("an inspected request filter fallback ignores delayed detail success", async () => {
  const detail = held("ID");
  const completed = request("req-paid", { Unsettled: false });
  const failed = request("req-failed", { Status: "503", Unsettled: true });
  const calls = mockGateway({
    "request.list": () => [completed, failed],
    "request.get": detail.reply,
  });
  await open("requests");

  select("req-paid");
  fireEvent.click(screen.getByRole("button", { name: "Failed" }));
  fireEvent.click(screen.getByRole("button", { name: "All" }));
  expect(panel().textContent).toContain("Request trace · req-failed");
  expect(selectedRow()).toContain("req-failed");

  await detail.settle("req-paid", completed);
  expect(panel().textContent).toContain("Request trace · req-failed");
  expect(panel().textContent).not.toContain("Loading request trace…");
  expect(calls.filter((call) => call.action === "request.get")).toEqual([
    { action: "request.get", input: { ID: "req-paid" } },
  ]);
  fireEvent.click(screen.getByRole("button", { name: "Settle charge" }));
  expect(dialog().getByLabelText<HTMLInputElement>("Request ID").value).toBe(
    "req-failed",
  );
});

test("an inspected request filter fallback ignores delayed detail failure", async () => {
  const detail = held("ID");
  const completed = request("req-paid", { Unsettled: false });
  const failed = request("req-failed", { Status: "503", Unsettled: true });
  mockGateway({
    "request.list": () => [completed, failed],
    "request.get": detail.reply,
  });
  await open("requests");

  select("req-paid");
  fireEvent.click(screen.getByRole("button", { name: "Failed" }));
  fireEvent.click(screen.getByRole("button", { name: "All" }));
  await detail.settle("req-paid", new Error("failed"));

  expect(panel().textContent).toContain("Request trace · req-failed");
  expect(within(panel()).queryByRole("alert")).toBeNull();
  expect(selectedRow()).toContain("req-failed");
});

test("a request excluded while loading cannot replace the matching trace", async () => {
  const detail = held("ID");
  const completed = request("req-paid", { Unsettled: false });
  const failed = request("req-failed", { Status: "503", Unsettled: false });
  mockGateway({
    "request.list": () => [completed, failed],
    "request.get": detail.reply,
  });
  await open("requests");

  select("req-paid");
  expect(panel().textContent).toContain("Loading request trace…");
  fireEvent.click(screen.getByRole("button", { name: "Failed" }));
  expect(panel().textContent).toContain("Request trace · req-failed");
  expect(panel().textContent).not.toContain("Loading request trace…");
  await detail.settle("req-paid", completed);
  expect(panel().textContent).toContain("Request trace · req-failed");
  expect(selectedRow()).toContain("req-failed");

  const search = screen.getByRole("searchbox");
  select("req-failed");
  fireEvent.change(search, { target: { value: "req-missing" } });
  await detail.settle("req-failed", new Error("failed"));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText("Loading request trace…")).toBeNull();
  expect(screen.queryByRole("button", { name: "Settle charge" })).toBeNull();
  expect(
    screen.getByRole("heading", { name: "No matching requests" }),
  ).toBeTruthy();
});

test("a selection made as soon as the rows appear is kept", async () => {
  const detail = held("ID");
  const rows = [request("req-a"), request("req-b")];
  mockGateway({ "request.list": () => rows, "request.get": detail.reply });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/requests");
  // Click inside the observer callback, which runs after the rows are
  // committed and before the effects of that commit.
  const clicked = new Promise<void>((resolve) => {
    const observer = new MutationObserver(() => {
      if (!screen.queryByRole("button", { name: "Inspect req-b" })) return;
      observer.disconnect();
      select("req-b");
      resolve();
    });
    observer.observe(document.body, { childList: true, subtree: true });
  });
  render(<Console />);
  await clicked;

  expect(selectedRow()).toContain("req-b");
  expect(panel().textContent).toContain("Loading request trace…");
  await detail.settle("req-b", request("req-b"));
  expect(panel().textContent).toContain("Request trace · req-b");
});

test("an agent run can open a request by ID when the log is empty", async () => {
  const item = run("run-a");
  const calls = mockGateway({
    "run.list": () => [item],
    "run.get": () => trace(item),
    "request.list": () => [],
    "request.get": (input) => request(String(input.ID)),
  });
  await open("agent-runs");
  fireEvent.click(await screen.findByRole("button", { name: "req-run-a →" }));

  await screen.findByRole("heading", { name: "Request trace · req-run-a" });
  expect(screen.getByRole("heading", { name: "No records yet" })).toBeTruthy();
  expect(calls.filter((call) => call.action === "request.get")).toEqual([
    { action: "request.get", input: { ID: "req-run-a" } },
  ]);
});

test("late run replies cannot put another run's trace under the actions", async () => {
  const detail = held("RunID");
  const rows = [run("run-x"), run("run-a"), run("run-b", { StoppedAt: now })];
  mockGateway({ "run.list": () => rows, "run.get": detail.reply });
  await open("agent-runs");

  select("run-a");
  select("run-b");
  await detail.settle("run-a", trace(rows[1]));
  expect(panel().textContent).toContain("Loading run trace…");

  select("run-a");
  select("run-b");
  await detail.settle("run-b", trace(rows[2]));
  await detail.settle("run-a", trace(rows[1]));
  expect(panel().textContent).toContain("Run trace · run-b");
  expect(panel().textContent).toContain("call-run-b");
  expect(panel().textContent).not.toContain("run-a");
  expect(selectedRow()).toContain("run-b");
  expect(screen.queryByRole("button", { name: "Stop run" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Confirm termination" }));
  expect(dialog().getByLabelText<HTMLInputElement>("Run ID").value).toBe(
    "run-b",
  );
});

test("Stop run refreshes the selected run tree", async () => {
  let stoppedAt = zero;
  const current = () => run("run-1", { StoppedAt: stoppedAt });
  const calls = mockGateway({
    "run.list": () => [current()],
    "run.get": () => trace(current()),
    "run.stop": () => {
      stoppedAt = now;
      return { RunIDs: ["run-1"], Runtimes: [] };
    },
  });
  await open("agent-runs");
  await screen.findByText("Run tree");
  expect(panel().textContent).toContain("Running");

  fireEvent.click(screen.getByRole("button", { name: "Stop run" }));
  fireEvent.click(dialog().getByRole("button", { name: "Stop run" }));

  await waitFor(() => expect(panel().textContent).not.toContain("Running"));
  // Both the header badge and the run tree entry describe the stopped run.
  expect(within(panel()).getAllByText("Gateway blocked")).toHaveLength(2);
  expect(calls.filter((call) => call.action === "run.get")).toHaveLength(2);
});

test("Settle charge refreshes the selected request", async () => {
  let settled: Values = {};
  const current = () => request("req-1", settled);
  mockGateway({
    "request.list": () => [current()],
    "request.get": current,
    "usage.reconcile": () => {
      settled = {
        MicroUSD: 1200,
        Unsettled: false,
        ReconciliationEligible: false,
        Status: "settled",
      };
      return {};
    },
  });
  await open("requests");
  select("req-1");
  await screen.findByText("Request trace · req-1");

  fireEvent.click(screen.getByRole("button", { name: "Settle charge" }));
  fireEvent.change(dialog().getByLabelText("Verified charge in USD"), {
    target: { value: "0.0012" },
  });
  fireEvent.click(
    dialog().getByLabelText("I verified the final charge with the provider"),
  );
  fireEvent.click(dialog().getByRole("button", { name: "Settle a request" }));

  await waitFor(() => expect(panel().textContent).toContain("$0.0012"));
  expect(within(panel()).getByText("settled")).toBeTruthy();
  expect(
    within(panel()).queryByRole("button", { name: "Settle charge" }),
  ).toBeNull();
  expect(selectedRow()).toContain("$0.0012");
  expect(selectedRow()).toContain("req-1");
});

test("a refreshed log withdraws settlement while the previous trace stays visible", async () => {
  const detail = held("ID");
  let listed = request("req-b", { Attempts: [] });
  const calls = mockGateway({
    "request.list": () => [request("req-a"), listed],
    "request.get": detail.reply,
  });
  await open("requests");
  select("req-b");
  await detail.settle("req-b", request("req-b"));
  const settle = () =>
    within(panel()).queryByRole("button", { name: "Settle charge" });
  expect(settle()).toBeTruthy();

  listed = request("req-b", {
    Status: "reconciled",
    Unsettled: false,
    ReconciliationEligible: false,
    Attempts: [],
  });
  await refresh(calls, "request.get");
  expect(selectedRow()).toContain("reconciled");
  expect(panel().textContent).toContain("provider-req-b");
  expect(settle()).toBeNull();

  await detail.settle("req-b", listed);
  expect(within(panel()).getByText("reconciled")).toBeTruthy();
  expect(settle()).toBeNull();
});

test("an unchanged refresh keeps the selected request panel", async () => {
  const rows = [request("req-a"), request("req-b")];
  const calls = mockGateway({
    "request.list": () => rows,
    "request.get": (input) => request(String(input.ID)),
  });
  await open("requests");
  select("req-b");
  await screen.findByText("Request trace · req-b");
  const shown = panel().innerHTML;

  await refresh(calls, "request.get");
  expect(panel().innerHTML).toBe(shown);
  expect(selectedRow()).toContain("req-b");
});

test("a request detail retry after a refresh failure shows loading", async () => {
  let reads = 0;
  let resolveRetry: (value: unknown) => void = () => {};
  const retry = new Promise<unknown>((resolve) => {
    resolveRetry = resolve;
  });
  const row = request("req-1");
  const calls = mockGateway({
    "request.list": () => [row],
    "request.get": () => {
      reads++;
      if (reads === 1) return row;
      if (reads === 2) return new Error("failed");
      return retry;
    },
  });
  await open("requests");
  select("req-1");
  await screen.findByText("Request trace · req-1");

  await refresh(calls, "request.get");
  expect((await within(panel()).findByRole("alert")).textContent).toContain(
    "Request failed.",
  );

  const before = calls.filter((call) => call.action === "request.get").length;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(calls.filter((call) => call.action === "request.get").length).toBe(
      before + 1,
    ),
  );
  await screen.findByText(/^Updated /);
  expect(within(panel()).getByRole("status").textContent).toContain(
    "Loading request trace…",
  );
  expect(within(panel()).queryByRole("alert")).toBeNull();

  await act(async () => {
    resolveRetry(row);
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
  await screen.findByText("Request trace · req-1");
  expect(within(panel()).queryByRole("status")).toBeNull();
  expect(within(panel()).queryByRole("alert")).toBeNull();
});

test("an unchanged refresh keeps the selected run panel", async () => {
  const rows = [run("run-a"), run("run-b")];
  const calls = mockGateway({
    "run.list": () => rows,
    "run.get": (input) => trace(rows.find((item) => item.ID === input.RunID)!),
  });
  await open("agent-runs");
  await screen.findByText("Run tree");
  select("run-b");
  await screen.findByText("call-run-b");
  const shown = panel().innerHTML;

  await refresh(calls, "run.get");
  expect(panel().innerHTML).toBe(shown);
  expect(selectedRow()).toContain("run-b");
});

test("a failed run detail stays readable and recovers on refresh", async () => {
  let fail = true;
  const item = run("run-a");
  const calls = mockGateway({
    "run.list": () => [item],
    "run.get": () => (fail ? new Error("failed") : trace(item)),
  });
  await open("agent-runs");
  expect((await within(panel()).findByRole("alert")).textContent).toContain(
    "Request failed.",
  );

  await refresh(calls, "run.get");
  expect(within(panel()).getByRole("alert")).toBeTruthy();

  fail = false;
  await refresh(calls, "run.get");
  await screen.findByText("call-run-a");
  expect(within(panel()).queryByRole("alert")).toBeNull();
});
