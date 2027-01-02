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

function openUsage(records: Values[], permissions = ["manage", "view"]) {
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
      Permissions: { w: permissions },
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

test("the Usage ledger shows the year of each charge", async () => {
  openUsage(
    [2025, 2026].map((year) => ({
      ...record(`req-${year}`, "provider"),
      At: new Date(year, 0, 6, 9).toISOString(),
    })),
  );
  const table = await screen.findByRole("region", {
    name: "Usage records table",
  });
  const dates = within(table)
    .getAllByRole("row")
    .slice(1)
    .map((row) => within(row).getAllByRole("cell")[0].textContent);

  expect(dates).toEqual([
    expect.stringContaining("2025"),
    expect.stringContaining("2026"),
  ]);
});

test("only eligible Usage records open a prefilled settlement form", async () => {
  openUsage([
    ...["free", "provider", "estimated", "unknown"].map((basis) => ({
      ...record(`req-${basis}`, basis, basis),
      ReconciliationEligible: false,
    })),
    {
      ...record("req-awaiting-charge", "awaiting-charge", "unknown"),
      ReconciliationEligible: true,
    },
  ]);
  const table = await screen.findByRole("region", {
    name: "Usage records table",
  });
  const actions = within(table).getAllByRole("button", {
    name: "Settle req-awaiting-charge",
  });
  expect(actions).toHaveLength(1);
  fireEvent.click(actions[0]);
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByLabelText<HTMLInputElement>("Request ID").value).toBe(
    "req-awaiting-charge",
  );
  fireEvent.click(dialog.getByRole("button", { name: "Close" }));
  fireEvent.click(screen.getByRole("button", { name: "Settle a request" }));
  expect(
    within(screen.getByRole("dialog")).getByLabelText<HTMLInputElement>(
      "Request ID",
    ).value,
  ).toBe("");
});

test("a Usage viewer cannot settle an eligible request", async () => {
  openUsage(
    [
      {
        ...record("req-awaiting-charge", "awaiting-charge", "unknown"),
        ReconciliationEligible: true,
      },
    ],
    ["view"],
  );
  await screen.findByRole("region", { name: "Usage records table" });
  expect(screen.queryByRole("button", { name: /settle/i })).toBeNull();
});

// Each row as [provider, basis].
const rows = () =>
  within(screen.getByRole("region", { name: "Usage records table" }))
    .getAllByRole("row")
    .slice(1)
    .map((row) => {
      const cells = within(row).getAllByRole("cell");
      return [cells[2].textContent, cells[5].textContent];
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

function setPeriod(from: string, until: string) {
  fireEvent.change(screen.getByLabelText("From"), {
    target: { value: from },
  });
  fireEvent.change(screen.getByLabelText("Until"), {
    target: { value: until },
  });
}

function openAdvanced() {
  fireEvent.click(screen.getByRole("button", { name: "Advanced" }));
  return within(screen.getByRole("dialog", { name: "Group usage" }));
}

function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

test("an applied provider with no matches shows the filtered Usage empty state", async () => {
  openUsage([
    record("r1", "openai"),
    record("r2", "anthropic"),
    record("r3", "anthropic"),
  ]);
  await screen.findByRole("region", { name: "Usage records table" });
  showBreakdown();
  const table = { name: "Usage breakdown table" };
  expect(screen.getByRole("region", table)).toBeTruthy();

  applyProvider("unlisted");
  const noMatches = "No usage records match the applied filters";
  expect(await screen.findByText(noMatches)).toBeTruthy();
  expect(screen.queryByText("No usage recorded yet")).toBeNull();

  setProvider("");
  expect(screen.getByText(noMatches)).toBeTruthy();
  expect(screen.getByText(unapplied)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  expect(await screen.findByRole("region", table)).toBeTruthy();
  expect(screen.queryByText(noMatches)).toBeNull();
});

test("an empty Usage breakdown uses first-use guidance until a filter is applied", async () => {
  openUsage([]);
  await screen.findByText("No usage records");
  showBreakdown();
  const firstUse = "No usage recorded yet";
  expect(screen.getByText(firstUse)).toBeTruthy();

  setPeriod("2026-11-01T00:00", "");
  expect(screen.getByText(firstUse)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  expect(
    await screen.findByText("No usage records match the applied filters"),
  ).toBeTruthy();
  expect(screen.queryByText(firstUse)).toBeNull();
});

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

  setPeriod("2026-11-01T00:00", "2026-11-02T00:00");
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

test("Advanced refines the displayed Usage scope and preserves its request boundaries", async () => {
  const fixture = openUsage([
    record("r1", "openai"),
    record("r2", "anthropic"),
  ]);
  await screen.findByRole("region", { name: "Usage records table" });

  const from = "2026-11-01T00:30";
  const until = "2026-11-02T00:30";
  setPeriod(from, until);
  applyProvider(" openai ");
  await waitFor(() => expect(rows()).toEqual([["openai", "provider"]]));

  setPeriod("2026-12-01T03:00", "2026-12-02T03:00");
  setProvider("anthropic");
  expect(screen.getByText(unapplied)).toBeTruthy();

  const dialog = openAdvanced();
  expect(dialog.getByLabelText<HTMLInputElement>("From (optional)").value).toBe(
    from,
  );
  expect(
    dialog.getByLabelText<HTMLInputElement>("Until (exclusive) (optional)")
      .value,
  ).toBe(until);
  expect(
    dialog.getByLabelText<HTMLInputElement>("Provider name (optional)").value,
  ).toBe("openai");
  fireEvent.change(dialog.getByLabelText("Model (optional)"), {
    target: { value: "openai-model" },
  });
  fireEvent.click(dialog.getByRole("button", { name: "Group usage" }));
  await dialog.findByText(/^Request ID/);

  expect(fixture.reads.at(-1)).toEqual({
    action: "usage.get",
    input: {
      From: new Date(from).toISOString(),
      To: new Date(until).toISOString(),
      Provider: "openai",
      GroupBy: "model",
      Model: "openai-model",
    },
  });
});

test("Advanced starts with empty filters when Usage is unfiltered", async () => {
  openUsage([record("r1", "openai")]);
  await screen.findByRole("region", { name: "Usage records table" });
  setPeriod("2026-11-01T00:30", "2026-11-02T00:30");
  setProvider("openai");

  const dialog = openAdvanced();
  for (const label of [
    "From (optional)",
    "Until (exclusive) (optional)",
    "Provider name (optional)",
  ]) {
    expect(dialog.getByLabelText<HTMLInputElement>(label).value).toBe("");
  }
});

test("invalid Advanced JSON reports its error and keeps focus visible", async () => {
  const fixture = openUsage([record("r1", "openai")]);
  await screen.findByRole("region", { name: "Usage records table" });
  fixture.reads.length = 0;

  const dialog = openAdvanced();
  const tags = dialog.getByLabelText<HTMLTextAreaElement>(
    "Cost tags (JSON object) (optional)",
  );
  fireEvent.change(tags, { target: { value: "{" } });
  const submit = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Group usage",
  });
  submit.focus();
  fireEvent.click(submit);

  expect(dialog.getByRole("alert").textContent).toBe(
    "Check the JSON in Cost tags (JSON object).",
  );
  expect(document.activeElement).toBe(tags);
  expect(fixture.reads).toEqual([]);
});

test.each(["From", "Until"])(
  "an incomplete %s filter keeps the applied report and sends no requests",
  async (label) => {
    const fixture = openUsage([record("r1", "openai"), record("r2", "other")]);
    await screen.findByRole("region", { name: "Usage records table" });
    const from = "2026-11-01T00:30";
    const until = "2026-11-02T00:30";
    setPeriod(from, until);
    applyProvider("openai");
    await waitFor(() => expect(rows()).toEqual([["openai", "provider"]]));
    fixture.reads.length = 0;

    const field = screen.getByLabelText<HTMLInputElement>(label);
    fireEvent.change(field, { target: { value: "" } });
    // Happy DOM has no segmented date editor. Real browsers return an empty
    // value plus badInput when the operator deletes just one date component.
    const validity = rs.spyOn(field, "validity", "get").mockReturnValue({
      ...field.validity,
      badInput: true,
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(screen.getByRole("alert").textContent).toBe(
      `Enter a complete ${label} date and time, or clear the field.`,
    );
    expect(field.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(field);
    expect(fixture.reads).toEqual([]);
    expect(rows()).toEqual([["openai", "provider"]]);

    validity.mockRestore();
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(fixture.reads).toHaveLength(2));
    const remainingBound =
      label === "From"
        ? { To: new Date(until).toISOString() }
        : { From: new Date(from).toISOString() };
    expect(fixture.reads).toEqual([
      {
        action: "usage.get",
        input: { ...remainingBound, Provider: "openai", GroupBy: "model" },
      },
      {
        action: "usage.list",
        input: { ...remainingBound, Provider: "openai" },
      },
    ]);
    expect(screen.queryByRole("alert")).toBeNull();
  },
);

test("an incomplete date on an unbounded Usage report shows unapplied changes", async () => {
  const fixture = openUsage([record("r1", "openai"), record("r2", "other")]);
  await screen.findByRole("region", { name: "Usage records table" });
  showBreakdown();
  const breakdownSnapshot = () =>
    within(screen.getByRole("region", { name: "Usage breakdown table" }))
      .getAllByRole("row")
      .map((row) => row.textContent);
  const before = breakdownSnapshot();
  fixture.reads.length = 0;

  const from = screen.getByLabelText<HTMLInputElement>("From");
  expect(from.value).toBe("");
  expect(screen.getByLabelText<HTMLInputElement>("Until").value).toBe("");
  expect(screen.queryByText(unapplied)).toBeNull();

  // Happy DOM has no segmented date editor. Chromium keeps the typed month
  // visible but reports an empty value and badInput while the date is incomplete.
  const validity = rs.spyOn(from, "validity", "get").mockReturnValue({
    ...from.validity,
    badInput: true,
  });
  fireEvent.input(from);

  expect(screen.getByText(unapplied)).toBeTruthy();
  expect(breakdownSnapshot()).toEqual(before);
  expect(fixture.reads).toEqual([]);

  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  expect(screen.getByRole("alert").textContent).toBe(
    "Enter a complete From date and time, or clear the field.",
  );
  expect(from.getAttribute("aria-invalid")).toBe("true");
  expect(document.activeElement).toBe(from);
  expect(fixture.reads).toEqual([]);
  expect(breakdownSnapshot()).toEqual(before);
  validity.mockRestore();
});

test.each([
  ["From", "Usage records (2)"],
  ["Until", "Breakdown"],
] as const)(
  "a partial %s date cleared on tab switch allows applying filters on %s",
  async (label, returnTab) => {
    const fixture = openUsage([record("r1", "openai"), record("r2", "other")]);
    await screen.findByRole("region", { name: "Usage records table" });
    fixture.reads.length = 0;
    const field = screen.getByLabelText<HTMLInputElement>(label);
    rs.spyOn(field, "validity", "get").mockReturnValue({
      ...field.validity,
      badInput: true,
    });
    fireEvent.input(field);
    expect(screen.getByText(unapplied)).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(screen.getByRole("alert").textContent).toBe(
      `Enter a complete ${label} date and time, or clear the field.`,
    );
    expect(fixture.reads).toEqual([]);

    fireEvent.click(
      screen.getByRole("tab", { name: "Billing reconciliation" }),
    );
    fireEvent.click(screen.getByRole("tab", { name: returnTab }));
    const remounted = screen.getByLabelText<HTMLInputElement>(label);
    expect(remounted).not.toBe(field);
    expect(remounted.value).toBe("");
    expect(screen.queryByText(unapplied)).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(remounted.getAttribute("aria-invalid")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(fixture.reads).toHaveLength(2));
    expect(fixture.reads.map(({ action }) => action).sort()).toEqual([
      "usage.get",
      "usage.list",
    ]);
  },
);

test("submitting the corrected Usage form clears the date range error", async () => {
  const fixture = openUsage([record("r1", "openai"), record("r2", "other")]);
  await screen.findByRole("region", { name: "Usage records table" });
  fixture.reads.length = 0;
  const from = "2026-11-02T00:30";
  const until = "2026-11-03T00:30";
  setPeriod(from, "2026-11-01T00:30");
  const apply = screen.getByRole<HTMLButtonElement>("button", {
    name: "Apply",
  });
  fireEvent.click(apply);
  expect(screen.getByRole("alert").textContent).toBe(
    "Until must be later than From.",
  );
  expect(fixture.reads).toEqual([]);

  setPeriod(from, until);
  setProvider(" openai ");
  fireEvent.submit(apply.form!);
  await waitFor(() => expect(rows()).toEqual([["openai", "provider"]]));
  expect(fixture.reads.map(({ input }) => input)).toEqual([
    {
      From: new Date(from).toISOString(),
      To: new Date(until).toISOString(),
      Provider: "openai",
      GroupBy: "model",
    },
    {
      From: new Date(from).toISOString(),
      To: new Date(until).toISOString(),
      Provider: "openai",
    },
  ]);
  expect(screen.queryByRole("alert")).toBeNull();
});

test("the Usage filters reject nonexistent local times on the spring-forward date", async () => {
  const zone = process.env.TZ;
  process.env.TZ = "America/New_York";
  try {
    const fixture = openUsage([record("r1", "openai")]);
    fixture.beforeRead(async (_, input) => {
      if (
        typeof input.From === "string" &&
        typeof input.To === "string" &&
        input.From >= input.To
      ) {
        return Response.json(
          {
            code: "invalid_argument",
            details: [
              {
                debug: { message: "From must be before To", field: "/From" },
              },
            ],
          },
          { status: 400 },
        );
      }
    });
    await screen.findByRole("region", { name: "Usage records table" });
    fixture.reads.length = 0;

    const from = screen.getByLabelText<HTMLInputElement>("From");
    const until = screen.getByLabelText<HTMLInputElement>("Until");
    const apply = screen.getByRole("button", { name: "Apply" });
    const nonexistentFrom =
      "The From time does not exist on this date in your local time zone. Choose another time.";
    const nonexistentUntil =
      "The Until time does not exist on this date in your local time zone. Choose another time.";
    const reversed = "Until must be later than From.";

    // 02:30 does not exist when the clock moves forward on March 8, 2026.
    setPeriod("2026-03-08T02:30", "2026-03-08T04:30");
    fireEvent.click(apply);
    expect(screen.getByRole("alert").textContent).toBe(nonexistentFrom);
    expect(from.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(from);
    expect(from.value).toBe("2026-03-08T02:30");
    expect(fixture.reads).toEqual([]);

    // A visibly increasing range ending at 03:15 must not send reversed bounds.
    fireEvent.change(until, { target: { value: "2026-03-08T03:15" } });
    fireEvent.click(apply);
    expect(screen.getByRole("alert").textContent).toBe(nonexistentFrom);
    expect(fixture.reads).toEqual([]);

    // A valid start of 01:30 with the same 03:15 end sends EST and EDT bounds.
    setPeriod("2026-03-08T01:30", "2026-03-08T03:15");
    fireEvent.click(apply);
    await waitFor(() => expect(fixture.reads).toHaveLength(2));
    expect(fixture.reads).toEqual([
      {
        action: "usage.get",
        input: {
          From: "2026-03-08T06:30:00.000Z",
          To: "2026-03-08T07:15:00.000Z",
          GroupBy: "model",
        },
      },
      {
        action: "usage.list",
        input: {
          From: "2026-03-08T06:30:00.000Z",
          To: "2026-03-08T07:15:00.000Z",
        },
      },
    ]);
    expect(screen.queryByRole("alert")).toBeNull();
    await waitFor(() => expect(rows()).toEqual([["openai", "provider"]]));
    fixture.reads.length = 0;

    // 02:30 is also rejected when it is the Until bound.
    fireEvent.change(until, { target: { value: "2026-03-08T02:30" } });
    fireEvent.click(apply);
    expect(screen.getByRole("alert").textContent).toBe(nonexistentUntil);
    expect(until.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(until);
    expect(fixture.reads).toEqual([]);
    expect(rows()).toEqual([["openai", "provider"]]);

    // A reversed range of existing times is still rejected before sending.
    setPeriod("2026-03-08T04:30", "2026-03-08T03:15");
    fireEvent.click(apply);
    expect(screen.getByRole("alert").textContent).toBe(reversed);
    expect(fixture.reads).toEqual([]);
    expect(rows()).toEqual([["openai", "provider"]]);
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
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

test.each([
  ["usage.list", "usage.get"],
  ["usage.get", "usage.list"],
] as const)(
  "both failed Usage reads keep the field explanation and request IDs when %s fails first",
  async (first, second) => {
    const fixture = openUsage([record("r1", "openai")]);
    await screen.findByRole("region", { name: "Usage records table" });
    fixture.reads.length = 0;
    const failures: string[] = [];
    fixture.beforeRead(async (action) => {
      if (action !== "usage.get" && action !== "usage.list") return;
      if (action === second) {
        await new Promise((resolve) => setTimeout(resolve, 300));
      }
      failures.push(action);
      if (action === "usage.get") {
        return Response.json(
          {
            code: "invalid_argument",
            requestId: "qa-report-400",
            details: [
              {
                debug: {
                  message: "The end must be after the start.",
                  field: "/To",
                },
              },
            ],
          },
          { status: 400 },
        );
      }
      return Response.json(
        { code: "unavailable", requestId: "qa-list-503" },
        { status: 503 },
      );
    });

    setPeriod("2026-11-01T00:00", "2026-11-02T00:00");
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    const alert = await screen.findByRole("alert", undefined, {
      timeout: 2000,
    });
    expect(alert.textContent).toBe(
      "The end must be after the start. (/To) Request ID qa-report-400 · " +
        "Could not verify the result. Check your connection and the current state before retrying. " +
        "Request ID qa-list-503",
    );
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(fixture.reads.map(({ action }) => action).sort()).toEqual([
      "usage.get",
      "usage.list",
    ]);
    expect(failures).toEqual([first, second]);
  },
);

test.each(["From", "Until"])(
  "clearing %s while the first bounded query is pending survives its reply",
  async (label) => {
    const fixture = openUsage([record("r1", "openai")]);
    await screen.findByRole("region", { name: "Usage records table" });
    const pending = deferred();
    fixture.beforeRead(async () => {
      await pending.promise;
    });
    const field = screen.getByLabelText<HTMLInputElement>(label);
    const value = "2026-11-20T12:00";
    fireEvent.change(field, { target: { value } });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(fixture.reads).toHaveLength(3));
    expect(fixture.reads.at(-1)?.input).toEqual({
      [label === "From" ? "From" : "To"]: new Date(value).toISOString(),
    });
    fireEvent.change(field, { target: { value: "" } });
    await act(async () => pending.resolve());

    expect(field.value).toBe("");
    expect(screen.getByText(unapplied)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(fixture.reads).toHaveLength(5));
    expect(fixture.reads.slice(3)).toEqual([
      { action: "usage.get", input: { GroupBy: "model" } },
      { action: "usage.list", input: {} },
    ]);
    expect(screen.queryByText(unapplied)).toBeNull();
  },
);
