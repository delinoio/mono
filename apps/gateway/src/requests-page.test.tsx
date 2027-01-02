// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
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

// Signs in on a Requests view. Each queued shadow or Playground reply is used once.
function openRequests(
  route: string,
  shadowReplies: (Response | Promise<Response>)[] = [],
  submittedInputs?: { action: string; input: Values }[],
  playgroundReplies: (Response | Promise<Response>)[] = [],
  permissions: string[] = ["manage", "view", "use"],
  requestList: Values[] = [],
) {
  const shadowInputs: Values[] = [];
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
    "request.list": requestList,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "playground" || action === "estimate")
      submittedInputs?.push({ action, input: JSON.parse(inputJson) });
    if (action === "playground" && playgroundReplies.length > 0) {
      return playgroundReplies.shift()!;
    }
    if (action === "shadow.compare") {
      shadowInputs.push(JSON.parse(inputJson));
      return shadowReplies.shift()!;
    }
    let result = results[action];
    if (action === "request.get") {
      const { ID } = JSON.parse(inputJson);
      result = requestList.find((request) => request.ID === ID);
    }
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", route);
  render(<Console />);
  return shadowInputs;
}

function shadowReport(requests: number) {
  return Response.json({
    requestId: "request-2",
    resultJson: JSON.stringify({
      Primary: { Requests: requests },
      Shadow: { Requests: requests },
    }),
  });
}

function playgroundReport() {
  return Response.json({
    requestId: "request-playground",
    resultJson: JSON.stringify([
      { Model: "First", Output: "Synthetic First", Status: 200 },
      { Model: "Second", Output: "Synthetic Second", Status: 200 },
    ]),
  });
}
function playgroundComparison(model: string) {
  return Response.json({
    requestId: "request-playground",
    resultJson: JSON.stringify([
      { Model: model, Output: `Synthetic ${model}`, Status: 200 },
    ]),
  });
}

function coincidingPlaygroundReport() {
  return Response.json({
    requestId: "request-playground",
    resultJson: JSON.stringify([
      {
        Alias: "First",
        Model: "Shared",
        Provider: "Vendor",
        Output: "Synthetic First",
        Status: 200,
      },
      {
        Alias: "Second",
        Model: "Shared",
        Provider: "Vendor",
        Output: "Synthetic Second",
        Status: 200,
      },
    ]),
  });
}

async function openShadowComparison(
  replies: (Response | Promise<Response>)[],
  requestList: Values[] = [],
) {
  const inputs = openRequests(
    "#!/requests/shadow",
    replies,
    undefined,
    [],
    undefined,
    requestList,
  );
  await screen.findByRole("tab", {
    name: "Shadow comparison",
    selected: true,
  });
  return inputs;
}

function submitShadowComparison() {
  fireEvent.click(
    screen.getByRole("button", { name: "Compare shadow traffic" }),
  );
}

function editShadowBound(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

test("Refresh updates both Shadow counts before another manual comparison", async () => {
  const requests = Array.from({ length: 4 }, (_, i) => ({ ID: String(i) }));
  const inputs = await openShadowComparison(
    [shadowReport(4), shadowReport(5), shadowReport(5)],
    requests,
  );
  expect(inputs).toEqual([]);
  submitShadowComparison();
  expect(await screen.findAllByRole("cell", { name: "4" })).toHaveLength(2);

  requests.push({ ID: "4" });
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  expect(await screen.findAllByRole("cell", { name: "5" })).toHaveLength(2);
  expect(inputs).toEqual([{}, {}]);

  submitShadowComparison();
  expect(await screen.findAllByRole("cell", { name: "5" })).toHaveLength(2);
  expect(inputs).toEqual([{}, {}, {}]);
});

test("a later refresh supersedes a pending Shadow comparison for the submitted range", async () => {
  let resolveReport!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => {
    resolveReport = resolve;
  });
  const inputs = await openShadowComparison([
    shadowReport(4),
    pending,
    shadowReport(6),
  ]);
  const from = "2026-11-01T00:00";
  editShadowBound("From (optional)", from);
  submitShadowComparison();
  await screen.findByText(/"Requests": 4/);

  const refresh = screen.getByRole("button", { name: "Refresh" });
  fireEvent.click(refresh);
  await waitFor(() => expect(inputs).toHaveLength(2));
  expect(screen.queryByText(/"Requests": 4/)).toBeNull();
  fireEvent.click(refresh);
  await screen.findByText(/"Requests": 6/);
  await act(async () => resolveReport(shadowReport(5)));
  expect(screen.getByText(/"Requests": 6/)).toBeTruthy();
  expect(inputs).toEqual(Array(3).fill({ From: new Date(from).toISOString() }));
});

test("a pending shadow report is discarded when its range is edited", async () => {
  let resolveReport!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => {
    resolveReport = resolve;
  });
  const inputs = await openShadowComparison([pending, shadowReport(4)]);
  const from = "2026-11-01T00:00";
  const editedFrom = "2026-11-04T00:00";
  const until = "2026-11-05T00:00";

  editShadowBound("From (optional)", from);
  editShadowBound("Until (optional)", until);
  submitShadowComparison();
  editShadowBound("From (optional)", editedFrom);
  await act(async () => resolveReport(shadowReport(17)));

  expect(screen.queryByText(/"Requests": 17/)).toBeNull();
  submitShadowComparison();
  await screen.findByText(/"Requests": 4/);
  expect(inputs).toEqual([
    { From: new Date(from).toISOString(), To: new Date(until).toISOString() },
    {
      From: new Date(editedFrom).toISOString(),
      To: new Date(until).toISOString(),
    },
  ]);
});

test("editing the end of a completed shadow comparison clears its report", async () => {
  const inputs = await openShadowComparison([shadowReport(17)]);
  const until = "2026-11-05T00:00";
  editShadowBound("Until (optional)", until);
  submitShadowComparison();
  await screen.findByText(/"Requests": 17/);

  editShadowBound("Until (optional)", "2026-11-06T00:00");
  expect(screen.queryByText(/"Requests": 17/)).toBeNull();
  editShadowBound("Until (optional)", until);
  expect(screen.queryByText(/"Requests": 17/)).toBeNull();
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  });
  expect(inputs).toHaveLength(1);
});

test("a shadow comparison shows error rates and costs for both groups", async () => {
  await openShadowComparison([
    Response.json({
      requestId: "request-2",
      resultJson: JSON.stringify({
        Primary: {
          Requests: 10,
          Successes: 8,
          Tokens: 1200,
          MicroUSD: 1_500_000,
          SuccessRate: 0.8,
          MeanDurationMS: 120,
        },
        Shadow: {
          Requests: 10,
          Successes: 9,
          Tokens: 1100,
          MicroUSD: 2_400_000,
          SuccessRate: 0.9,
          MeanDurationMS: 90,
        },
      }),
    }),
  ]);

  submitShadowComparison();
  const errorRow = (
    await screen.findByRole("rowheader", { name: "Error rate" })
  ).closest("tr");
  expect(errorRow).not.toBeNull();
  expect(within(errorRow!).getByText("20%")).toBeTruthy();
  expect(within(errorRow!).getByText("10%")).toBeTruthy();
  const costRow = screen.getByRole("rowheader", { name: "Cost" }).closest("tr");
  expect(costRow).not.toBeNull();
  expect(within(costRow!).getByText("$1.50")).toBeTruthy();
  expect(within(costRow!).getByText("$2.40")).toBeTruthy();
});

test("a shadow comparison marks metrics without samples as unavailable", async () => {
  await openShadowComparison([
    Response.json({
      requestId: "request-2",
      resultJson: JSON.stringify({
        Primary: {
          Requests: 1,
          Successes: 0,
          Tokens: 120,
          MicroUSD: 1_000,
          SuccessRate: 0,
          MeanDurationMS: 120,
        },
        Shadow: {
          Requests: 0,
          Successes: 0,
          Tokens: 0,
          MicroUSD: 0,
          Unsettled: 0,
          SuccessRate: 0,
          MeanDurationMS: 0,
        },
      }),
    }),
  ]);

  submitShadowComparison();
  const errorRow = (
    await screen.findByRole("rowheader", { name: "Error rate" })
  ).closest("tr");
  expect(errorRow).not.toBeNull();
  expect(
    within(errorRow!)
      .getAllByRole("cell")
      .map((cell) => cell.textContent),
  ).toEqual(["100%", "Unavailable"]);
  const latencyRow = screen
    .getByRole("rowheader", { name: "Latency" })
    .closest("tr");
  expect(latencyRow).not.toBeNull();
  expect(
    within(latencyRow!)
      .getAllByRole("cell")
      .map((cell) => cell.textContent),
  ).toEqual(["120 ms", "Unavailable"]);
  expect(screen.queryByText("No comparable traffic")).toBeNull();
});

test("a shadow comparison explains when the range contains no comparable traffic", async () => {
  await openShadowComparison([
    Response.json({
      requestId: "request-2",
      resultJson: JSON.stringify({
        Primary: {
          Requests: 0,
          Successes: 0,
          Tokens: 0,
          MicroUSD: 0,
          Unsettled: 0,
          SuccessRate: 0,
          MeanDurationMS: 0,
        },
        Shadow: {
          Requests: 0,
          Successes: 0,
          Tokens: 0,
          MicroUSD: 0,
          Unsettled: 0,
          SuccessRate: 0,
          MeanDurationMS: 0,
        },
      }),
    }),
  ]);

  submitShadowComparison();
  expect(await screen.findByText("No comparable traffic")).toBeTruthy();
  expect(
    screen.getByText(
      "No primary or shadow requests were recorded in the selected range. Adjust the range or wait for requests to complete, then compare again.",
    ),
  ).toBeTruthy();
  expect(screen.queryByRole("table")).toBeNull();
  expect(screen.getByText("Raw JSON")).toBeTruthy();
});

test("a shadow comparison marks costs with unsettled requests as partial", async () => {
  await openShadowComparison([
    Response.json({
      requestId: "request-2",
      resultJson: JSON.stringify({
        Primary: {
          Requests: 10,
          Successes: 8,
          Tokens: 1200,
          MicroUSD: 1_500_000,
          Unsettled: 2,
          SuccessRate: 0.8,
          MeanDurationMS: 120,
        },
        Shadow: {
          Requests: 10,
          Successes: 9,
          Tokens: 1100,
          MicroUSD: 2_400_000,
          Unsettled: 0,
          SuccessRate: 0.9,
          MeanDurationMS: 90,
        },
      }),
    }),
  ]);

  submitShadowComparison();
  const costRow = (
    await screen.findByRole("rowheader", { name: "Cost" })
  ).closest("tr");
  expect(costRow).not.toBeNull();
  expect(within(costRow!).getByText("$1.50 (partial)")).toBeTruthy();
  expect(within(costRow!).getByText("$2.40")).toBeTruthy();
  expect(within(costRow!).queryByText("$2.40 (partial)")).toBeNull();
  const unsettledRow = screen
    .getByRole("rowheader", { name: "Unsettled" })
    .closest("tr");
  expect(unsettledRow).not.toBeNull();
  expect(within(unsettledRow!).getByText("2")).toBeTruthy();
  expect(within(unsettledRow!).getByText("0")).toBeTruthy();
});

test("a failed shadow comparison removes the earlier report", async () => {
  await openShadowComparison([
    shadowReport(41),
    Response.json(
      { code: "invalid_argument", message: "invalid" },
      { status: 400 },
    ),
  ]);

  submitShadowComparison();
  await screen.findByText(/"Requests": 41/);
  submitShadowComparison();
  await screen.findByRole("alert");
  expect(screen.queryByText(/"Requests": 41/)).toBeNull();
});

test("Shadow comparison rejects local times skipped by a forward clock change", async () => {
  const zone = process.env.TZ;
  process.env.TZ = "America/New_York";
  try {
    const inputs = await openShadowComparison([
      shadowReport(4),
      shadowReport(5),
    ]);
    const from = screen.getByLabelText<HTMLInputElement>("From (optional)");
    const until = screen.getByLabelText<HTMLInputElement>("Until (optional)");
    const time = new Intl.DateTimeFormat("en", {
      timeStyle: "short",
      timeZone: "UTC",
    });
    const boundary = new Intl.DateTimeFormat("en", {
      dateStyle: "medium",
      timeStyle: "short",
      timeZone: "UTC",
    });
    const nonexistentFrom = `The From time ${time.format(
      new Date(Date.UTC(2027, 2, 14, 2, 30)),
    )} does not exist in your local time zone. The clock jumps forward from ${boundary.format(
      new Date(Date.UTC(2027, 2, 14, 2, 0)),
    )} to ${boundary.format(
      new Date(Date.UTC(2027, 2, 14, 3, 0)),
    )}. Choose another time.`;
    const nonexistentUntil = `The Until time ${time.format(
      new Date(Date.UTC(2027, 2, 14, 2, 30)),
    )} does not exist in your local time zone. The clock jumps forward from ${boundary.format(
      new Date(Date.UTC(2027, 2, 14, 2, 0)),
    )} to ${boundary.format(
      new Date(Date.UTC(2027, 2, 14, 3, 0)),
    )}. Choose another time.`;

    // On March 14, 2027, America/New_York skips from 02:00 to 03:00.
    editShadowBound("From (optional)", "2027-03-14T02:30");
    editShadowBound("Until (optional)", "2027-03-14T03:00");
    submitShadowComparison();
    expect(inputs).toEqual([]);
    expect(screen.getByRole("alert").textContent).toBe(nonexistentFrom);
    expect(from.getAttribute("aria-invalid")).toBe("true");
    expect(from.getAttribute("aria-describedby")).toBeTruthy();
    expect(document.activeElement).toBe(from);
    expect(from.value).toBe("2027-03-14T02:30");
    expect(until.value).toBe("2027-03-14T03:00");

    // A valid earlier start sends the EST and EDT bounds that the fields show.
    editShadowBound("From (optional)", "2027-03-14T01:30");
    submitShadowComparison();
    await waitFor(() =>
      expect(inputs).toEqual([
        {
          From: "2027-03-14T06:30:00.000Z",
          To: "2027-03-14T07:00:00.000Z",
        },
      ]),
    );
    await screen.findAllByRole("cell", { name: "4" });
    expect(screen.queryByRole("alert")).toBeNull();

    // The skipped hour is rejected when it is the Until bound as well.
    editShadowBound("Until (optional)", "2027-03-14T02:30");
    submitShadowComparison();
    expect(inputs).toHaveLength(1);
    expect(screen.getByRole("alert").textContent).toBe(nonexistentUntil);
    expect(until.getAttribute("aria-invalid")).toBe("true");
    expect(until.getAttribute("aria-describedby")).toBeTruthy();
    expect(document.activeElement).toBe(until);

    // A descending range is rejected before dispatch.
    editShadowBound("From (optional)", "2027-03-14T04:00");
    editShadowBound("Until (optional)", "2027-03-14T03:00");
    submitShadowComparison();
    expect(inputs).toHaveLength(1);
    expect(screen.getByRole("alert").textContent).toBe(
      "Until must be later than From.",
    );
    expect(until.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(until);
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
});

test("a new Playground comparison clears the earlier comparison while pending and after it fails", async () => {
  let resolveFailure!: (response: Response) => void;
  const pendingFailure = new Promise<Response>((resolve) => {
    resolveFailure = resolve;
  });
  const submitted: { action: string; input: Values }[] = [];
  openRequests("#!/requests/playground", [], submitted, [
    playgroundReport(),
    pendingFailure,
  ]);
  await screen.findByRole("tab", { name: "Playground", selected: true });
  const aliases = screen.getByLabelText("Model aliases, comma-separated");
  fireEvent.change(screen.getByLabelText("Virtual API key"), {
    target: { value: "secret-token" },
  });
  fireEvent.change(aliases, { target: { value: "First, Second" } });
  fireEvent.change(screen.getByLabelText("Input"), {
    target: { value: "dummy-input-marker" },
  });
  fireEvent.click(screen.getByLabelText("I authorize these calls and charges"));
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Compare models" }));
  });
  await screen.findByText("Synthetic First");
  expect(screen.getByText("Synthetic Second")).toBeTruthy();

  fireEvent.change(aliases, { target: { value: "Third" } });
  fireEvent.click(screen.getByLabelText("I authorize these calls and charges"));
  fireEvent.click(screen.getByRole("button", { name: "Compare models" }));

  expect(
    (
      screen.getByRole("button", {
        name: "Running models…",
      }) as HTMLButtonElement
    ).disabled,
  ).toBe(true);
  expect(
    screen.queryByRole("heading", { name: "Comparison results" }),
  ).toBeNull();
  expect(screen.queryByText("Synthetic First")).toBeNull();
  expect(screen.queryByText("Synthetic Second")).toBeNull();

  await act(async () => {
    resolveFailure(Response.json({ code: "unavailable" }, { status: 500 }));
  });
  await screen.findByRole("alert");
  expect(
    screen.queryByRole("heading", { name: "Comparison results" }),
  ).toBeNull();
  expect(screen.queryByText("Synthetic First")).toBeNull();
  expect(screen.queryByText("Synthetic Second")).toBeNull();
  expect(submitted).toEqual([
    {
      action: "playground",
      input: {
        Token: "secret-token",
        Models: ["First", "Second"],
        Text: "dummy-input-marker",
        Confirm: true,
      },
    },
    {
      action: "playground",
      input: {
        Token: "secret-token",
        Models: ["Third"],
        Text: "dummy-input-marker",
        Confirm: true,
      },
    },
  ]);
});

test("Playground cards identify coinciding models by their requested alias", async () => {
  const submitted: { action: string; input: Values }[] = [];
  openRequests("#!/requests/playground", [], submitted, [
    coincidingPlaygroundReport(),
  ]);
  await screen.findByRole("tab", { name: "Playground", selected: true });
  fireEvent.change(screen.getByLabelText("Virtual API key"), {
    target: { value: "secret-token" },
  });
  fireEvent.change(screen.getByLabelText("Model aliases, comma-separated"), {
    target: { value: "First, Second" },
  });
  fireEvent.change(screen.getByLabelText("Input"), {
    target: { value: "dummy-input-marker" },
  });
  fireEvent.click(screen.getByLabelText("I authorize these calls and charges"));
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Compare models" }));
  });

  const firstCard = within(
    (await screen.findByRole("heading", { name: "First → Shared" })).closest(
      "article",
    )!,
  );
  const secondCard = within(
    screen
      .getByRole("heading", { name: "Second → Shared" })
      .closest("article")!,
  );
  expect(firstCard.getByText("Vendor")).toBeTruthy();
  expect(firstCard.getByText("Synthetic First")).toBeTruthy();
  expect(secondCard.getByText("Vendor")).toBeTruthy();
  expect(secondCard.getByText("Synthetic Second")).toBeTruthy();
  expect(submitted).toEqual([
    {
      action: "playground",
      input: {
        Token: "secret-token",
        Models: ["First", "Second"],
        Text: "dummy-input-marker",
        Confirm: true,
      },
    },
  ]);
});

test("a view-only viewer sees empty Request log guidance without the Playground action", async () => {
  openRequests("#!/requests/playground", [], undefined, [], ["view"]);
  await screen.findByRole("tab", { name: "Request log", selected: true });
  expect(screen.queryByRole("tab", { name: "Playground" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Open Playground" })).toBeNull();
  expect(
    screen.getByText(
      "Send an inference request to /v1 to see it in the request log.",
    ),
  ).toBeTruthy();
  expect(screen.queryByText(/Open Playground/)).toBeNull();
});

test("an operator with Playground permission sees the Playground empty guidance", async () => {
  openRequests("#!/requests");
  await screen.findByRole("tab", { name: "Request log", selected: true });
  expect(
    screen.getByText(
      "Send an inference request to /v1 or select “Open Playground” above to compare models.",
    ),
  ).toBeTruthy();
});

test("the request trace distinguishes an unsettled charge from a zero-cost cache hit", async () => {
  openRequests(
    "#!/requests",
    [],
    undefined,
    [],
    ["view"],
    [
      { ID: "uncertain", Status: "uncertain", Unsettled: true, MicroUSD: 0 },
      { ID: "cached", Status: "ok", Hit: true, MicroUSD: 0 },
    ],
  );

  fireEvent.click(
    await screen.findByRole("button", { name: "Inspect uncertain" }),
  );
  const uncertainTrace = within(
    screen.getByRole("region", { name: "Request trace · uncertain" }),
  );
  await uncertainTrace.findByRole("heading", {
    name: "Request trace · uncertain",
  });
  expect(uncertainTrace.getByText("Unsettled")).toBeTruthy();
  expect(uncertainTrace.queryByText("$0.00")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Inspect cached" }));
  const cachedTrace = within(
    screen.getByRole("region", { name: "Request trace · cached" }),
  );
  await cachedTrace.findByRole("heading", { name: "Request trace · cached" });
  expect(cachedTrace.getByText("Cache hit")).toBeTruthy();
  expect(cachedTrace.getByText("$0.00")).toBeTruthy();
  expect(cachedTrace.queryByText("Unsettled")).toBeNull();
});

test("the route column distinguishes two providers for the same alias and model", async () => {
  openRequests(
    "#!/requests",
    [],
    undefined,
    [],
    ["view"],
    [
      {
        ID: "req-first",
        Alias: "same",
        Model: "Shared",
        Provider: "FirstVendor",
        Status: "200",
        DurationMS: 10,
        MicroUSD: 0,
        Attempts: [
          {
            Provider: "FirstVendor",
            Model: "Shared",
            Status: 200,
            DurationMS: 10,
          },
        ],
      },
      {
        ID: "req-second",
        Alias: "same",
        Model: "Shared",
        Provider: "SecondVendor",
        Status: "200",
        DurationMS: 12,
        MicroUSD: 0,
        Attempts: [
          {
            Provider: "SecondVendor",
            Model: "Shared",
            Status: 200,
            DurationMS: 12,
          },
        ],
      },
    ],
  );

  const firstRow = (
    await screen.findByRole("button", { name: "Inspect req-first" })
  ).closest("tr")!;
  const secondRow = screen
    .getByRole("button", { name: "Inspect req-second" })
    .closest("tr")!;
  expect(
    within(firstRow).getByText("same → FirstVendor / Shared"),
  ).toBeTruthy();
  expect(
    within(secondRow).getByText("same → SecondVendor / Shared"),
  ).toBeTruthy();

  fireEvent.click(
    within(firstRow).getByRole("button", { name: "Inspect req-first" }),
  );
  const firstTrace = within(
    await screen.findByRole("region", { name: "Request trace · req-first" }),
  );
  await firstTrace.findByRole("heading", {
    name: "Request trace · req-first",
  });
  expect(firstTrace.getByText("1. FirstVendor / Shared")).toBeTruthy();
  expect(firstTrace.queryByText(/SecondVendor/)).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Inspect req-second" }));
  const secondTrace = within(
    await screen.findByRole("region", { name: "Request trace · req-second" }),
  );
  await secondTrace.findByRole("heading", {
    name: "Request trace · req-second",
  });
  expect(secondTrace.getByText("1. SecondVendor / Shared")).toBeTruthy();
  expect(secondTrace.queryByText(/FirstVendor/)).toBeNull();
});

test("a successful Playground comparison refreshes the Request log", async () => {
  let resolveComparison!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => {
    resolveComparison = resolve;
  });
  const requests: Values[] = [{ ID: "Seed" }];
  openRequests(
    "#!/requests/playground",
    [],
    undefined,
    [pending],
    ["manage", "view", "use"],
    requests,
  );
  await screen.findByRole("tab", { name: "Playground", selected: true });
  fireEvent.change(screen.getByLabelText("Virtual API key"), {
    target: { value: "secret-token" },
  });
  fireEvent.change(screen.getByLabelText("Model aliases, comma-separated"), {
    target: { value: "New" },
  });
  fireEvent.change(screen.getByLabelText("Input"), {
    target: { value: "comparison-marker" },
  });
  fireEvent.click(screen.getByLabelText("I authorize these calls and charges"));
  fireEvent.click(screen.getByRole("button", { name: "Compare models" }));
  expect(
    (
      screen.getByRole("button", {
        name: "Running models…",
      }) as HTMLButtonElement
    ).disabled,
  ).toBe(true);

  requests.push({ ID: "New" });
  await act(async () => resolveComparison(playgroundComparison("New")));
  await screen.findByText("Synthetic New");
  fireEvent.click(tab("Request log"));
  await screen.findByText("New");
  expect(screen.getByText("Seed")).toBeTruthy();
});

function tab(name: string) {
  return screen.getByRole("tab", { name });
}

function press(key: string) {
  fireEvent.keyDown(document.activeElement!, { key });
}

function tabStops() {
  return screen
    .getAllByRole("tab")
    .filter((item) => item.tabIndex === 0)
    .map((item) => item.textContent);
}

test("arrow, Home and End keys move focus between tabs without selecting", async () => {
  openRequests("#!/requests");
  await screen.findByRole("tab", { name: "Request log", selected: true });
  // The console focuses the title in an effect of the render that shows the
  // tabs, and that effect can still be pending here. React queued it with
  // setImmediate, so it runs before this immediate and cannot take the focus
  // back from the tabs.
  await new Promise((resolve) => setImmediate(resolve));
  expect(tabStops()).toEqual(["Request log"]);

  act(() => tab("Request log").focus());
  press("ArrowRight");
  expect(document.activeElement).toBe(tab("Playground"));
  expect(tabStops()).toEqual(["Playground"]);
  press("End");
  expect(document.activeElement).toBe(tab("Shadow comparison"));
  press("ArrowRight");
  expect(document.activeElement).toBe(tab("Request log"));
  press("ArrowLeft");
  expect(document.activeElement).toBe(tab("Shadow comparison"));
  press("Home");
  expect(document.activeElement).toBe(tab("Request log"));
  press("End");
  expect(tab("Request log").getAttribute("aria-selected")).toBe("true");
  expect(location.hash).toBe("#!/requests");

  // Leaving the list returns the tab stop to the selected tab.
  act(() => screen.getByRole("tabpanel").focus());
  expect(tabStops()).toEqual(["Request log"]);
});

test("every tab controls the panel that shows the selected tab", async () => {
  openRequests("#!/requests");
  await screen.findByRole("tab", { name: "Request log", selected: true });
  const panel = screen.getByRole("tabpanel", { name: "Request log" });
  for (const item of screen.getAllByRole("tab")) {
    expect(item.getAttribute("aria-controls")).toBe(panel.id);
  }

  fireEvent.click(tab("Shadow comparison"));
  expect(screen.getByRole("tabpanel", { name: "Shadow comparison" })).toBe(
    panel,
  );
  expect(tabStops()).toEqual(["Shadow comparison"]);
  expect(panel.textContent).toContain("Compare shadow traffic");
});

test("the selected and keyboard-focused Requests tabs are brought into view", async () => {
  const descriptor = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    "scrollIntoView",
  );
  const scrolled: HTMLElement[] = [];
  const scrollOptions: ScrollIntoViewOptions[] = [];
  const scrollIntoView = function (
    this: HTMLElement,
    options?: ScrollIntoViewOptions,
  ) {
    scrolled.push(this);
    scrollOptions.push(options ?? {});
  };
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
    configurable: true,
    value: scrollIntoView,
  });

  try {
    openRequests("#!/requests/shadow");
    await screen.findByRole("tab", {
      name: "Shadow comparison",
      selected: true,
    });
    expect(scrollOptions.at(-1)).toEqual({
      block: "nearest",
      inline: "nearest",
    });
    expect(scrolled.at(-1)).toBe(tab("Shadow comparison"));

    fireEvent.click(tab("Request log"));
    await screen.findByRole("tab", { name: "Request log", selected: true });
    window.history.back();
    await screen.findByRole("tab", {
      name: "Shadow comparison",
      selected: true,
    });
    expect(scrolled.at(-1)).toBe(tab("Shadow comparison"));

    act(() => tab("Request log").focus());
    expect(scrolled.at(-1)).toBe(tab("Request log"));
    press("End");
    expect(document.activeElement).toBe(tab("Shadow comparison"));
    expect(scrolled.at(-1)).toBe(tab("Shadow comparison"));
    expect(scrollOptions.at(-1)).toEqual({
      block: "nearest",
      inline: "nearest",
    });
    press("Home");
    expect(document.activeElement).toBe(tab("Request log"));
    expect(scrolled.at(-1)).toBe(tab("Request log"));
  } finally {
    if (descriptor) {
      Object.defineProperty(
        HTMLElement.prototype,
        "scrollIntoView",
        descriptor,
      );
    } else {
      Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
    }
  }
});

function playgroundForm() {
  return {
    token: screen.getByLabelText("Virtual API key"),
    aliases: screen.getByLabelText("Model aliases, comma-separated"),
    prompt: screen.getByLabelText("Input"),
    consent: screen.getByRole("checkbox", {
      name: "I authorize these calls and charges",
    }) as HTMLInputElement,
  };
}

test("the Playground charge consent ends when the aliases change", async () => {
  openRequests("#!/requests/playground");
  await screen.findByRole("tab", { name: "Playground", selected: true });
  const { aliases, consent } = playgroundForm();
  fireEvent.change(aliases, { target: { value: "alpha, beta" } });
  fireEvent.click(consent);
  expect(consent.checked).toBe(true);

  // The same aliases keep the consent, however they are spaced or ordered.
  fireEvent.change(aliases, { target: { value: "beta,alpha," } });
  expect(consent.checked).toBe(true);

  fireEvent.change(aliases, { target: { value: "gamma, delta" } });
  expect(consent.checked).toBe(false);

  // Switching tabs does not bring the consent back.
  fireEvent.click(tab("Request log"));
  fireEvent.click(tab("Playground"));
  expect(playgroundForm().consent.checked).toBe(false);
});

test("the Playground charge consent ends when the prompt or token changes", async () => {
  const submitted: { action: string; input: Values }[] = [];
  openRequests("#!/requests/playground", [], submitted);
  await screen.findByRole("tab", { name: "Playground", selected: true });
  const form = playgroundForm();
  fireEvent.change(form.token, { target: { value: "secret-token" } });
  fireEvent.change(form.aliases, { target: { value: "alpha, beta" } });
  fireEvent.change(form.prompt, { target: { value: "First prompt" } });
  fireEvent.click(form.consent);

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Compare models" }));
  });
  expect(submitted).toHaveLength(1);

  // A new prompt is a new set of calls and needs a new authorization.
  fireEvent.change(form.prompt, { target: { value: "Second prompt" } });
  expect(form.consent.checked).toBe(false);
  fireEvent.click(form.consent);

  // A new virtual key token changes the key that is charged.
  fireEvent.change(form.token, { target: { value: "other-token" } });
  expect(form.consent.checked).toBe(false);
  fireEvent.click(form.consent);

  // Both the model list and the prompt change together.
  fireEvent.change(form.aliases, { target: { value: "gamma, delta" } });
  fireEvent.change(form.prompt, { target: { value: "Third prompt" } });
  expect(form.consent.checked).toBe(false);

  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Compare models" }));
  });
  expect(screen.getByRole("alert").textContent).toBe(
    "Authorize these calls and charges before you run them.",
  );
  expect(submitted).toHaveLength(1);
});

test("Estimate cost copies the Playground alias and prompt, not its token", async () => {
  openRequests("#!/requests/playground");
  await screen.findByRole("tab", { name: "Playground", selected: true });
  fireEvent.change(screen.getByLabelText("Virtual API key"), {
    target: { value: "secret-token" },
  });
  fireEvent.change(screen.getByLabelText("Model aliases, comma-separated"), {
    target: { value: "coding-primary" },
  });
  fireEvent.change(screen.getByLabelText("Input"), {
    target: { value: "Explain this example" },
  });

  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));

  const estimate = within(screen.getByRole("dialog"));
  expect(
    (estimate.getByLabelText("Model alias (optional)") as HTMLInputElement)
      .value,
  ).toBe("coding-primary");
  expect((estimate.getByLabelText("Input") as HTMLTextAreaElement).value).toBe(
    "Explain this example",
  );
  expect(estimate.queryByDisplayValue("secret-token")).toBeNull();
});

test("Playground rejects repeated and oversized model alias lists before dispatch", async () => {
  const submitted: { action: string; input: Values }[] = [];
  openRequests("#!/requests/playground", [], submitted, [playgroundReport()]);
  await screen.findByRole("tab", { name: "Playground", selected: true });
  fireEvent.change(screen.getByLabelText("Virtual API key"), {
    target: { value: "secret-token" },
  });
  fireEvent.change(screen.getByLabelText("Input"), {
    target: { value: "Explain this example" },
  });
  const { aliases, consent } = playgroundForm();

  fireEvent.change(aliases, { target: { value: "First, Second" } });
  fireEvent.click(consent);
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Compare models" }));
  });
  await screen.findByText("Synthetic First");
  expect(
    screen.getByRole("heading", { name: "Comparison results" }),
  ).toBeTruthy();
  expect(submitted).toHaveLength(1);

  fireEvent.change(aliases, {
    target: { value: "First, Second, First" },
  });
  fireEvent.click(consent);
  const submit = screen.getByRole("button", { name: "Compare models" });
  submit.focus();
  await act(async () => {
    fireEvent.click(submit);
  });
  expect(screen.getByRole("alert").textContent).toBe(
    "Each model alias must be different. Remove the repeated aliases: First.",
  );
  expect(document.activeElement).toBe(aliases);
  expect(
    screen.queryByRole("heading", { name: "Comparison results" }),
  ).toBeNull();
  expect(screen.queryByText("Synthetic First")).toBeNull();
  expect(submitted).toHaveLength(1);

  const seventeen = Array.from({ length: 17 }, (_, index) => `m${index + 1}`);
  fireEvent.change(aliases, { target: { value: seventeen.join(", ") } });
  fireEvent.click(consent);
  const retry = screen.getByRole("button", { name: "Compare models" });
  retry.focus();
  await act(async () => {
    fireEvent.click(retry);
  });
  expect(screen.getByRole("alert").textContent).toBe(
    "Enter 1 to 16 distinct model aliases.",
  );
  expect(document.activeElement).toBe(aliases);
  expect(
    screen.queryByRole("heading", { name: "Comparison results" }),
  ).toBeNull();
  expect(submitted).toHaveLength(1);

  fireEvent.change(aliases, {
    target: { value: seventeen.slice(0, 16).join(", ") },
  });
  fireEvent.click(consent);
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Compare models" }));
  });
  expect(submitted.at(-1)).toEqual({
    action: "playground",
    input: {
      Token: "secret-token",
      Models: seventeen.slice(0, 16),
      Text: "Explain this example",
      Confirm: true,
    },
  });
});

test("Playground and cost estimates submit the same exact prompt text", async () => {
  const submitted: { action: string; input: Values }[] = [];
  openRequests("#!/requests/playground", [], submitted);
  await screen.findByRole("tab", { name: "Playground", selected: true });
  const prompt = "  Explain this example\n  with exact spacing\n\n";
  fireEvent.change(screen.getByLabelText("Virtual API key"), {
    target: { value: "secret-token" },
  });
  fireEvent.change(screen.getByLabelText("Model aliases, comma-separated"), {
    target: { value: "coding-primary" },
  });
  fireEvent.change(screen.getByLabelText("Input"), {
    target: { value: prompt },
  });
  fireEvent.click(screen.getByLabelText("I authorize these calls and charges"));
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Compare models" }));
  });
  expect(submitted.at(-1)).toEqual({
    action: "playground",
    input: {
      Token: "secret-token",
      Models: ["coding-primary"],
      Text: prompt,
      Confirm: true,
    },
  });

  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));
  const estimate = within(screen.getByRole("dialog"));
  fireEvent.change(estimate.getByLabelText("Virtual key ID"), {
    target: { value: "key-id" },
  });
  await act(async () => {
    fireEvent.click(estimate.getByRole("button", { name: "Estimate cost" }));
  });
  expect(submitted.at(-1)).toEqual({
    action: "estimate",
    input: { Key: "key-id", Model: "coding-primary", Text: prompt },
  });
  expect(submitted[0].input.Text).toBe(submitted[1].input.Text);
});
