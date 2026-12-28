// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import {
  cleanup,
  act,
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

const record = (ID: string, Provider: string, Basis = "provider") => ({
  ID,
  Provider,
  Model: `${Provider}-model`,
  Basis,
  Usage: { Input: 1, Output: 0 },
  MicroUSD: 1000,
});

function openUsage(records: Values[]) {
  const reads: { action: string; input: Values }[] = [];
  let beforeRead:
    ((action: string, input: Values) => Promise<Response | void>) | undefined;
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
      Permissions: { w: ["manage", "view"] },
    },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson);
    let result = results[action];
    if (action === "usage.list" || action === "usage.get") {
      reads.push({ action, input });
      const matching = records.filter(
        (r) => !input.Provider || r.Provider === input.Provider,
      );
      const override = await beforeRead?.(action, input);
      if (override) return override;
      const totals = {
        Requests: matching.length,
        Tokens: matching.length,
        MicroUSD: matching.length * 1000,
      };
      result =
        action === "usage.list"
          ? matching
          : {
              ...totals,
              Groups: matching.length
                ? { [String(matching[0].Model)]: totals }
                : {},
            };
    }
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage/records");
  render(<Console />);
  return {
    reads,
    setRecords(next: Values[]) {
      records = next;
    },
    beforeRead(handler?: typeof beforeRead) {
      beforeRead = handler;
    },
  };
}

// Each row as [provider, basis].
const rows = () =>
  within(screen.getByRole("region", { name: "Usage records table" }))
    .getAllByRole("row")
    .slice(1)
    .map((row) => {
      const cells = within(row).getAllByRole("cell");
      return [cells[1].textContent, cells[4].textContent];
    });

const refresh = () =>
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));

const setProvider = (provider: string) => {
  fireEvent.change(screen.getByLabelText("Provider"), {
    target: { value: provider },
  });
};

const applyProvider = (provider: string) => {
  setProvider(provider);
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
};

const requestsKpi = () =>
  screen.getByText("Requests", { selector: ".kpi-card *" }).closest("article")
    ?.textContent;

const showBreakdown = () =>
  fireEvent.click(screen.getByRole("tab", { name: "Breakdown" }));
const showRecords = () =>
  fireEvent.click(screen.getByRole("tab", { name: /^Usage records/ }));
const unapplied = "The filter changes are not applied to these results.";

function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

test("refresh replaces only the applied Usage scope when both replies arrive", async () => {
  const outsideScope = [
    record("r2", "anthropic", "estimated"),
    record("r3", "anthropic", "unknown"),
  ];
  const fixture = openUsage([
    record("r1", "openai", "unknown"),
    ...outsideScope,
  ]);
  await screen.findByRole("region", { name: "Usage records table" });

  fireEvent.change(screen.getByLabelText("From"), {
    target: { value: "2026-11-01T00:00" },
  });
  fireEvent.change(screen.getByLabelText("Until"), {
    target: { value: "2026-11-02T00:00" },
  });
  applyProvider("openai");
  await waitFor(() => expect(rows()).toEqual([["openai", "unknown"]]));

  // One request settles and another matching request arrives.
  fixture.setRecords([
    record("r1", "openai"),
    ...outsideScope,
    record("r4", "openai"),
  ]);
  const ledger = deferred();
  fixture.beforeRead(async (action) => {
    if (action === "usage.list") await ledger.promise;
  });
  showBreakdown();
  expect(requestsKpi()).toBe("Requests11 estimated / unsettled");
  refresh();
  await waitFor(() => expect(fixture.reads).toHaveLength(5));
  expect(fixture.reads.slice(3)).toEqual(fixture.reads.slice(1, 3));
  expect(fixture.reads[3].input).toEqual({
    Provider: "openai",
    From: new Date("2026-11-01T00:00").toISOString(),
    To: new Date("2026-11-02T00:00").toISOString(),
    GroupBy: "model",
  });
  expect(requestsKpi()).toBe("Requests11 estimated / unsettled");
  expect(screen.getByText("Loading Usage…")).toBeTruthy();

  ledger.resolve();
  await waitFor(() => expect(requestsKpi()).toBe("Requests2All settled"));
  const breakdown = screen.getByRole("region", {
    name: "Usage breakdown table",
  });
  expect(within(breakdown).getByText("openai-model")).toBeTruthy();
  expect(within(breakdown).queryByText("anthropic-model")).toBeNull();
  expect(screen.getByRole("tab", { name: "Usage records (2)" })).toBeTruthy();
  showRecords();
  expect(rows()).toEqual([
    ["openai", "provider"],
    ["openai", "provider"],
  ]);
  expect(screen.getByText("2 matching records")).toBeTruthy();
});

test("a page refresh replaces the Usage records before Apply", async () => {
  const fixture = openUsage([record("r1", "openai")]);
  await screen.findByRole("region", { name: "Usage records table" });

  fixture.setRecords([record("r1", "openai"), record("r2", "anthropic")]);
  refresh();

  await waitFor(() =>
    expect(rows()).toEqual([
      ["openai", "provider"],
      ["anthropic", "provider"],
    ]),
  );
});

test("refresh retries the failed Usage scope and clears the error on success", async () => {
  const fixture = openUsage([
    record("r1", "openai"),
    record("r2", "anthropic", "unknown"),
  ]);
  await screen.findByRole("region", { name: "Usage records table" });
  applyProvider("openai");
  await waitFor(() => expect(rows()).toEqual([["openai", "provider"]]));

  fixture.beforeRead(async (action) => {
    if (action === "usage.get")
      return Response.json(
        { code: "internal", requestId: "failed-report" },
        { status: 500 },
      );
  });
  applyProvider("anthropic");
  expect((await screen.findByRole("alert")).textContent).toContain(
    "failed-report",
  );
  expect(screen.getByText(unapplied)).toBeTruthy();
  expect(
    screen.getByText("Stale data. Refresh to check for changes."),
  ).toBeTruthy();
  expect(rows()).toEqual([["openai", "provider"]]);

  fixture.beforeRead();
  refresh();
  await waitFor(() => expect(rows()).toEqual([["anthropic", "unknown"]]));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText(unapplied)).toBeNull();
});

test("a delayed reply keeps edits unapplied and refresh uses the submitted scope", async () => {
  const fixture = openUsage([
    record("r1", "free"),
    record("r2", "paid", "unknown"),
  ]);
  await screen.findByRole("region", { name: "Usage records table" });
  const pending = deferred();
  fixture.beforeRead(async () => {
    await pending.promise;
  });
  applyProvider("free");
  await waitFor(() => expect(fixture.reads).toHaveLength(3));
  setProvider("paid");
  await act(async () => pending.resolve());

  expect(rows()).toEqual([["free", "provider"]]);
  expect((screen.getByLabelText("Provider") as HTMLInputElement).value).toBe(
    "paid",
  );
  expect(screen.getByText(unapplied)).toBeTruthy();
  refresh();
  await waitFor(() =>
    expect(fixture.reads.slice(3)).toEqual(fixture.reads.slice(1, 3)),
  );
  await screen.findByRole("button", { name: "Apply" });
  expect(rows()).toEqual([["free", "provider"]]);
  expect(screen.getByText(unapplied)).toBeTruthy();

  applyProvider("paid");
  await waitFor(() => expect(rows()).toEqual([["paid", "unknown"]]));
  expect(screen.queryByText(unapplied)).toBeNull();
});
