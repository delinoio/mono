// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

const day = 86_400_000;

/** A retirement time relative to the test clock. */
const inDays = (days: number) =>
  new Date(Date.now() + days * day).toISOString();

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.useRealTimers();
  rs.restoreAllMocks();
});

interface Held {
  input: Values;
  /** Answers the request with the rows of the named models, or fails it. */
  release: (models: string[] | Error) => Promise<void>;
  /** Answers the request with these rows. */
  releaseRows: (rows: Values[] | Error) => Promise<void>;
}

/**
 * Signs in as an owner on the retirements tab. Each `model.retirements` request
 * stays pending until the test releases it.
 */
function openRetirements(overrides: Values = {}) {
  const requests: Held[] = [];
  const arrivals = new Set<() => void>();
  requestArrivals.set(requests, arrivals);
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
    "model.list": [
      { Provider: "alpha", ID: "alpha-model" },
      { Provider: "beta", ID: "beta-model" },
    ],
    ...overrides,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation((_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const reply = (result: unknown) =>
      Response.json({ resultJson: JSON.stringify(result ?? null) });
    if (action !== "model.retirements") {
      return Promise.resolve(reply(results[action] ?? []));
    }
    return new Promise<Response>((resolve) => {
      const releaseRows = (rows: Values[] | Error) =>
        act(async () => {
          resolve(
            rows instanceof Error
              ? Response.json({ code: "internal" }, { status: 500 })
              : reply(rows),
          );
          // Lets the console read the response body and render it.
          await new Promise((done) => setTimeout(done, 0));
        });
      requests.push({
        input: JSON.parse(inputJson) as Values,
        release: (models) =>
          releaseRows(
            models instanceof Error
              ? models
              : models.map((ID) => ({
                  Provider: "alpha",
                  ID,
                  RetiresAt: inDays(6),
                })),
          ),
        releaseRows,
      });
      for (const wake of arrivals) wake();
      arrivals.clear();
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models/retirements");
  render(<Console />);
  return requests;
}

/** Wakes a waiting `request` call when the console sends another request. */
const requestArrivals = new WeakMap<Held[], Set<() => void>>();

/**
 * Returns the request with the given number, once the console has sent it.
 * Waits for the fetch mock to receive it instead of polling on a timer.
 */
async function request(requests: Held[], number: number) {
  while (requests.length <= number) {
    const arrivals = requestArrivals.get(requests)!;
    // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
    await new Promise<void>((wake) => arrivals.add(wake));
  }
  return requests[number];
}

function pill(name: string) {
  return screen.getByRole("button", { name });
}

function selected(name: string) {
  return pill(name).getAttribute("aria-pressed") === "true";
}

const row = (model: string) => screen.queryByText(`alpha / ${model}`);

const checking = () => screen.queryByText("Checking retirements…");

/** Finishes the first load without rows, then selects 90 and then 365 days. */
async function selectTwoWindows() {
  const requests = openRetirements();
  await (await request(requests, 0)).release([]);
  fireEvent.click(pill("90 days"));
  fireEvent.click(pill("365 days"));
  const ninety = await request(requests, 1);
  const year = await request(requests, 2);
  expect(requests.map((r) => r.input)).toEqual([
    { Days: 30 },
    { Days: 90 },
    { Days: 365 },
  ]);
  return { ninety, year };
}

test("a late reply for an earlier window changes nothing", async () => {
  const { ninety, year } = await selectTwoWindows();
  await year.release(["year-model"]);
  await ninety.release(["ninety-model"]);

  expect(row("year-model")).toBeTruthy();
  expect(row("ninety-model")).toBeNull();
  expect(selected("365 days")).toBe(true);
});

test("a late failure for an earlier window shows no error", async () => {
  const { ninety, year } = await selectTwoWindows();
  await year.release(["year-model"]);
  await ninety.release(new Error("failed"));

  expect(row("year-model")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("the tab stays pending until the selected window replies", async () => {
  const { ninety, year } = await selectTwoWindows();
  await ninety.release(["ninety-model"]);

  expect(checking()).toBeTruthy();
  expect(row("ninety-model")).toBeNull();

  await year.release(["year-model"]);
  expect(checking()).toBeNull();
  expect(row("year-model")).toBeTruthy();
});

test("a new selection clears the error of the previous one", async () => {
  const requests = openRetirements();
  await (await request(requests, 0)).release([]);
  fireEvent.click(pill("90 days"));
  await (await request(requests, 1)).release(new Error("failed"));
  expect(screen.getByRole("alert").textContent).toContain("Request failed.");

  fireEvent.click(pill("365 days"));
  await (await request(requests, 2)).release(["year-model"]);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(row("year-model")).toBeTruthy();
});

const empty = () => screen.queryByText("No retirements in this window");

test("a failed first load is not shown as an empty list", async () => {
  const requests = openRetirements();
  const first = await request(requests, 0);
  // The console sends this request from an effect, and React renders the
  // pending state in a later task. Wait for the text, not only the request.
  await expect.poll(checking).toBeTruthy();
  await first.release(new Error("failed"));

  expect(screen.getByRole("alert").textContent).toContain("Request failed.");
  expect(empty()).toBeNull();
});

test("a failed window change after an empty result shows no empty state", async () => {
  const requests = openRetirements();
  await (await request(requests, 0)).release([]);
  fireEvent.click(pill("90 days"));
  await (await request(requests, 1)).release(new Error("failed"));

  expect(screen.getByRole("alert")).toBeTruthy();
  expect(empty()).toBeNull();
});

test("an empty result shows the empty state", async () => {
  const requests = openRetirements();
  await (await request(requests, 0)).release([]);

  expect(empty()).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

function openTab(name: RegExp) {
  fireEvent.click(screen.getByRole("tab", { name }));
}

/** Selects a provider on the Catalog tab and opens the retirements again. */
function reopenWithProvider(provider: string) {
  openTab(/^Catalog/);
  fireEvent.change(screen.getByLabelText("Filter by provider"), {
    target: { value: provider },
  });
  openTab(/^Upcoming retirements/);
}

const scope = (provider: string) =>
  screen.queryByText(
    `Showing only ${provider}. You can change the provider filter on the Catalog tab.`,
  );

test("each visit reads the list for the current provider filter", async () => {
  const requests = openRetirements();
  await (await request(requests, 0)).release(["all-model"]);
  expect(scope("alpha")).toBeNull();

  reopenWithProvider("alpha");
  const alpha = await request(requests, 1);
  expect(alpha.input).toEqual({ Days: 30, Provider: "alpha" });
  expect(row("all-model")).toBeNull();
  await alpha.release([]);
  expect(scope("alpha")).toBeTruthy();
  expect(
    screen.getByText(
      "No configured alpha models are scheduled to retire within 30 days.",
    ),
  ).toBeTruthy();

  reopenWithProvider("");
  const all = await request(requests, 2);
  expect(all.input).toEqual({ Days: 30 });
  await all.release(["all-model", "other-model"]);
  expect(scope("alpha")).toBeNull();
  expect(row("all-model")).toBeTruthy();
  expect(row("other-model")).toBeTruthy();
});

test("a provider named all limits the list", async () => {
  const requests = openRetirements({
    "model.list": [
      { Provider: "all", ID: "all-model" },
      { Provider: "beta", ID: "beta-model" },
    ],
  });
  await (await request(requests, 0)).release([]);

  reopenWithProvider("all");
  const scoped = await request(requests, 1);
  expect(scoped.input).toEqual({ Days: 30, Provider: "all" });
  await scoped.release([]);
  expect(scope("all")).toBeTruthy();
});

test("each window of a filtered list keeps the provider", async () => {
  const requests = openRetirements();
  await (await request(requests, 0)).release([]);
  reopenWithProvider("alpha");
  await (await request(requests, 1)).release([]);

  fireEvent.click(pill("90 days"));
  await (await request(requests, 2)).release(["ninety-model"]);
  fireEvent.click(pill("365 days"));
  await (await request(requests, 3)).release(["year-model"]);

  expect(requests.slice(2).map((r) => r.input)).toEqual([
    { Days: 90, Provider: "alpha" },
    { Days: 365, Provider: "alpha" },
  ]);
  expect(row("year-model")).toBeTruthy();
  expect(row("ninety-model")).toBeNull();
});

test("the custom window starts with the selected provider and window", async () => {
  const requests = openRetirements();
  await (await request(requests, 0)).release([]);
  reopenWithProvider("alpha");
  await (await request(requests, 1)).release([]);

  fireEvent.click(pill("90 days"));
  await (await request(requests, 2)).release([]);

  fireEvent.click(pill("Custom window"));
  const days = screen.getByLabelText<HTMLInputElement>(/^Days ahead/);
  const provider = screen.getByLabelText<HTMLInputElement>(/^Provider name/);
  expect(days.value).toBe("90");
  expect(provider.value).toBe("alpha");

  fireEvent.submit(days.closest("form")!);
  const custom = await request(requests, 3);
  expect(custom.input).toEqual({ Days: 90, Provider: "alpha" });
  await custom.release([]);
});

test("the custom window omits the provider for all providers", async () => {
  const requests = openRetirements();
  await (await request(requests, 0)).release([]);

  fireEvent.click(pill("90 days"));
  await (await request(requests, 1)).release([]);

  fireEvent.click(pill("Custom window"));
  const days = screen.getByLabelText<HTMLInputElement>(/^Days ahead/);
  expect(days.value).toBe("90");
  expect(screen.getByLabelText<HTMLInputElement>(/^Provider name/).value).toBe(
    "",
  );

  fireEvent.submit(days.closest("form")!);
  const custom = await request(requests, 2);
  expect(custom.input).toEqual({ Days: 90 });
  await custom.release([]);
});

test("a late reply for an earlier provider changes nothing", async () => {
  const requests = openRetirements();
  const all = await request(requests, 0);
  reopenWithProvider("beta");
  await (await request(requests, 1)).release(["beta-model"]);
  await all.release(["all-model"]);

  expect(row("beta-model")).toBeTruthy();
  expect(row("all-model")).toBeNull();
});

test("a failed reload keeps no rows of the previous provider", async () => {
  const requests = openRetirements();
  await (await request(requests, 0)).release(["all-model"]);
  reopenWithProvider("beta");
  await (await request(requests, 1)).release(new Error("failed"));

  expect(screen.getByRole("alert")).toBeTruthy();
  expect(row("all-model")).toBeNull();
  expect(empty()).toBeNull();
});

test("the custom window rejects Days above 3650 before sending", async () => {
  const requests = openRetirements();
  await (await request(requests, 0)).release([]);
  fireEvent.click(pill("Custom window"));
  const days = (await screen.findByLabelText(
    /^Days ahead/,
  )) as HTMLInputElement;
  expect(days.min).toBe("0");
  expect(days.max).toBe("3650");
  const submit = screen.getByRole("button", { name: "Upcoming retirements" });
  fireEvent.change(days, { target: { value: "3651" } });
  days.focus();
  fireEvent.click(submit);
  expect(screen.getByRole("alert").textContent).toBe(
    "Enter a whole number from 0 to 3650 for Days ahead (0–3650).",
  );
  expect(document.activeElement).toBe(days);
  expect(requests).toHaveLength(1);

  fireEvent.change(days, { target: { value: "3650" } });
  fireEvent.click(submit);
  const custom = await request(requests, 1);
  expect(custom.input).toEqual({ Days: 3650 });
  await custom.release([]);
});
test("a past retirement is neither counted nor listed", async () => {
  const models = [
    { Provider: "alpha", ID: "past-model", RetiresAt: inDays(-723) },
    { Provider: "alpha", ID: "soon-model", RetiresAt: inDays(6) },
    { Provider: "alpha", ID: "later-model", RetiresAt: inDays(60) },
  ];
  const requests = openRetirements({ "model.list": models });
  // `model.retirements` returns past retirements of the window too.
  await (await request(requests, 0)).releaseRows(models.slice(0, 2));

  await expect.poll(() => row("soon-model")).toBeTruthy();
  expect(row("past-model")).toBeNull();
  expect(
    screen.getByRole("tab", { name: /^Upcoming retirements/ }).textContent,
  ).toBe("Upcoming retirements1");

  openTab(/^Catalog/);
  expect(
    screen.getByText("1 model is scheduled to retire within 30 days."),
  ).toBeTruthy();
});

test("the tab badge counts only upcoming retirements of the selected provider and window", async () => {
  const requests = openRetirements({
    "model.list": [
      { Provider: "alpha", ID: "alpha-later", RetiresAt: inDays(60) },
      { Provider: "beta", ID: "beta-soon", RetiresAt: inDays(10) },
    ],
  });
  await (await request(requests, 0)).release([]);
  const badge = () =>
    screen.getByRole("tab", { name: /^Upcoming retirements/ }).textContent;
  expect(badge()).toBe("Upcoming retirements1");

  reopenWithProvider("alpha");
  const alpha = await request(requests, 1);
  expect(alpha.input).toEqual({ Days: 30, Provider: "alpha" });
  await alpha.release([]);
  expect(empty()).toBeTruthy();
  expect(badge()).toBe("Upcoming retirements");

  fireEvent.click(pill("90 days"));
  const ninety = await request(requests, 2);
  expect(ninety.input).toEqual({ Days: 90, Provider: "alpha" });
  await ninety.release(["alpha-later"]);
  expect(badge()).toBe("Upcoming retirements1");
});

test("a retirement expires in the row and tab count without another interaction", async () => {
  const now = Date.parse("2026-12-30T00:00:00Z");
  rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
  const retiring = {
    Provider: "alpha",
    ID: "expiring-model",
    RetiresAt: new Date(now + 1800).toISOString(),
  };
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
    "model.list": [retiring],
    "model.retirements": [retiring],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models/retirements");
  await act(async () => {
    render(<Console />);
    for (let i = 0; i < 20; i++) await Promise.resolve();
  });

  expect(row("expiring-model")).toBeTruthy();
  expect(
    screen.getByRole("tab", { name: /^Upcoming retirements/ }).textContent,
  ).toBe("Upcoming retirements1");

  act(() => rs.advanceTimersByTime(3600));
  expect(row("expiring-model")).toBeNull();
  expect(
    screen.getByRole("tab", { name: /^Upcoming retirements/ }).textContent,
  ).toBe("Upcoming retirements");

  openTab(/^Catalog/);
  expect(screen.queryByText(/scheduled to retire within 30 days/)).toBeNull();
  openTab(/^Upcoming retirements/);
  await act(async () => {
    for (let i = 0; i < 20; i++) await Promise.resolve();
  });
  expect(row("expiring-model")).toBeNull();
  expect(
    screen.getByRole("tab", { name: /^Upcoming retirements/ }).textContent,
  ).toBe("Upcoming retirements");
});

test("catalog retirement dates distinguish the same day in different years", async () => {
  const retirementDate = (year: number) =>
    new Date(year, 9, 23, 12).toISOString();
  const requests = openRetirements({
    "model.list": [
      {
        Provider: "alpha",
        ID: "first-retirement",
        RetiresAt: retirementDate(2027),
      },
      {
        Provider: "alpha",
        ID: "second-retirement",
        RetiresAt: retirementDate(2028),
      },
    ],
  });
  await (await request(requests, 0)).release([]);
  openTab(/^Catalog/);

  expect(screen.getByText(/Retires.*2027/)).toBeTruthy();
  expect(screen.getByText(/Retires.*2028/)).toBeTruthy();
});

test("a page refresh reads the open list again", async () => {
  const models = [
    { Provider: "alpha", ID: "first-model", RetiresAt: inDays(6) },
  ];
  const requests = openRetirements({ "model.list": models });
  await (await request(requests, 0)).release(["first-model"]);
  fireEvent.click(pill("90 days"));
  await (await request(requests, 1)).release(["first-model"]);

  models.push({ Provider: "alpha", ID: "added-model", RetiresAt: inDays(6) });
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));

  const refreshed = await request(requests, 2);
  expect(refreshed.input).toEqual({ Days: 90 });
  await refreshed.release(["first-model", "added-model"]);
  expect(row("added-model")).toBeTruthy();
  expect(
    screen.getByRole("tab", { name: /^Upcoming retirements/ }).textContent,
  ).toBe("Upcoming retirements2");
});

test("catalog refresh keeps an available provider but does not restore a removed one", async () => {
  const models = [
    { Provider: "alpha", ID: "alpha-model" },
    { Provider: "beta", ID: "beta-model" },
    { Provider: "gamma", ID: "gamma-model" },
  ];
  const requests = openRetirements({ "model.list": models });
  await (await request(requests, 0)).release([]);
  openTab(/^Catalog/);
  const provider =
    screen.getByLabelText<HTMLSelectElement>("Filter by provider");
  fireEvent.change(provider, { target: { value: "alpha" } });

  models[0] = { Provider: "alpha", ID: "new-alpha-model" };
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText("new-alpha-model");
  expect(provider.value).toBe("alpha");
  expect(screen.queryByText("beta-model")).toBeNull();

  const removed = models.shift()!;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText("beta-model");
  expect(provider.value).toBe("");
  expect(screen.getByText("gamma-model")).toBeTruthy();

  openTab(/^Upcoming retirements/);
  const all = await request(requests, 1);
  expect(all.input).toEqual({ Days: 30 });
  await all.release([]);
  openTab(/^Catalog/);

  models.unshift(removed);
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText("new-alpha-model");
  expect(
    screen.getByLabelText<HTMLSelectElement>("Filter by provider").value,
  ).toBe("");
  expect(screen.getByText("beta-model")).toBeTruthy();
  expect(screen.getByText("gamma-model")).toBeTruthy();
});

test("the first retirement reload after a provider disappears is unfiltered", async () => {
  const models = [
    { Provider: "alpha", ID: "alpha-model", RetiresAt: inDays(6) },
    { Provider: "beta", ID: "beta-model", RetiresAt: inDays(6) },
    { Provider: "gamma", ID: "gamma-model", RetiresAt: inDays(6) },
  ];
  const requests = openRetirements({ "model.list": models });
  await (await request(requests, 0)).release([]);
  reopenWithProvider("alpha");
  const alpha = await request(requests, 1);
  expect(alpha.input).toEqual({ Days: 30, Provider: "alpha" });
  expect(scope("alpha")).toBeTruthy();

  models.shift();
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  const refreshed = await request(requests, 2);
  expect(refreshed.input).toEqual({ Days: 30 });
  expect(scope("alpha")).toBeNull();
  await refreshed.releaseRows(models);
  await alpha.release(["alpha-model"]);
  expect(screen.getByText("beta / beta-model")).toBeTruthy();
  expect(screen.getByText("gamma / gamma-model")).toBeTruthy();
  expect(row("alpha-model")).toBeNull();
  expect(requests).toHaveLength(3);
});

/** Opens **Edit** for a catalog model and returns the retirement input. */
async function editModel(id: string) {
  const edit = await screen.findByRole("button", {
    name: new RegExp(`^Edit ${id} from `),
  });
  fireEvent.click(edit);
  return screen.getByLabelText<HTMLInputElement>(/^Retirement/);
}

test("a retirement row shows recent and potential key impact alongside aliases", async () => {
  const retiring = {
    Provider: "alpha",
    ID: "retiring-model",
    RetiresAt: inDays(5),
    Replacement: "alpha-next",
    Aliases: ["coding"],
    RecentKeys: ["recent-key"],
    PotentialKeys: ["potential-key"],
  };
  const requests = openRetirements({
    "model.review": [],
    "model.list": [
      {
        Provider: "alpha",
        ID: "retiring-model",
        RetiresAt: retiring.RetiresAt,
        Replacement: "alpha-next",
      },
    ],
  });
  await (await request(requests, 0)).releaseRows([retiring]);
  await expect.poll(() => row("retiring-model")).toBeTruthy();
  const entry = row("retiring-model")!.closest(".inset-row")!;
  expect(entry.textContent).toContain("Recommended replacement: alpha-next");
  expect(entry.textContent).toContain("Affected aliases: coding");
  expect(entry.textContent).toContain("Recent keys: recent-key");
  expect(entry.textContent).toContain("Potential keys: potential-key");

  // The custom result keeps both key references and their distinct roles.
  fireEvent.click(pill("Custom window"));
  const days = await screen.findByLabelText<HTMLInputElement>(/^Days ahead/);
  fireEvent.submit(days.closest("form")!);
  const custom = await request(requests, 1);
  expect(custom.input).toEqual({ Days: 30 });
  await custom.releaseRows([retiring]);
  const dialog = await screen.findByRole("dialog");
  const shown = JSON.parse(
    dialog.querySelector(".code-block")?.textContent ?? "",
  );
  expect(shown).toEqual([retiring]);
});

test("the model editor keeps or clears the saved retirement", async () => {
  // A time with seconds, which the input does not show.
  const scheduled = {
    Provider: "alpha",
    ID: "scheduled-model",
    Context: 10_000,
    RetiresAt: new Date(2030, 0, 2, 15, 26, 30).toISOString(),
  };
  const requests = openRetirements({
    "model.list": [
      scheduled,
      {
        Provider: "alpha",
        ID: "open-model",
        RetiresAt: "0001-01-01T00:00:00Z",
      },
    ],
  });
  await (await request(requests, 0)).release([]);
  openTab(/^Catalog/);
  const fetched = rs.mocked(globalThis.fetch);
  const saved = () =>
    fetched.mock.calls
      .map(([, options]) => JSON.parse(String(options?.body)))
      .filter(({ action }) => action === "model.set")
      .map(({ inputJson }) => JSON.parse(inputJson));
  const save = () =>
    fireEvent.submit(screen.getByLabelText(/^Retirement/).closest("form")!);

  expect((await editModel("open-model")).value).toBe("");
  fireEvent.click(screen.getByRole("button", { name: "Close" }));

  expect((await editModel("scheduled-model")).value).toBe("2030-01-02T15:26");
  fireEvent.change(screen.getByLabelText(/^Context limit/), {
    target: { value: "10001" },
  });
  save();
  await expect.poll(() => saved().length).toBe(1);
  expect(saved()[0]).toEqual({
    Provider: "alpha",
    ID: "scheduled-model",
    Context: 10_001,
  });

  fireEvent.click(screen.getByRole("button", { name: "Close" }));
  fireEvent.change(await editModel("scheduled-model"), {
    target: { value: "" },
  });
  save();
  await expect.poll(() => saved().length).toBe(2);
  expect(saved()[1]).toEqual({
    Provider: "alpha",
    ID: "scheduled-model",
    Clear: ["RetiresAt"],
  });
});

test("the model editor keeps the offset of a repeated hour and rejects ambiguous or nonexistent times", async () => {
  const zone = process.env.TZ;
  process.env.TZ = "America/New_York";
  try {
    const requests = openRetirements({
      "model.list": [
        {
          Provider: "alpha",
          ID: "repeated-model",
          Context: 10_000,
          RetiresAt: "2027-11-07T06:30:00Z",
        },
        {
          Provider: "alpha",
          ID: "spring-model",
          Context: 10_000,
          RetiresAt: "2027-03-13T06:30:00Z",
        },
      ],
    });
    await (await request(requests, 0)).release([]);
    openTab(/^Catalog/);
    const fetched = rs.mocked(globalThis.fetch);
    const saved = () =>
      fetched.mock.calls
        .map(([, options]) => JSON.parse(String(options?.body)))
        .filter(({ action }) => action === "model.set")
        .map(({ inputJson }) => JSON.parse(inputJson));
    const save = () =>
      fireEvent.submit(screen.getByLabelText(/^Retirement/).closest("form")!);

    const repeated = await editModel("repeated-model");
    expect(repeated.value).toBe("2027-11-07T01:30");
    fireEvent.change(repeated, { target: { value: "2027-11-07T01:31" } });
    fireEvent.change(screen.getByLabelText(/^Context limit/), {
      target: { value: "10001" },
    });
    save();
    await expect.poll(() => saved().length).toBe(1);
    expect(saved()[0]).toEqual({
      Provider: "alpha",
      ID: "repeated-model",
      Context: 10_001,
      RetiresAt: "2027-11-07T06:31:00.000Z",
    });
    fireEvent.click(screen.getByRole("button", { name: "Close" }));

    // An unchanged retirement keeps its saved instant in a repeated hour.
    await editModel("repeated-model");
    fireEvent.change(screen.getByLabelText(/^Context limit/), {
      target: { value: "10002" },
    });
    save();
    await expect.poll(() => saved().length).toBe(2);
    expect(saved()[1]).toEqual({
      Provider: "alpha",
      ID: "repeated-model",
      Context: 10_002,
    });
    fireEvent.click(screen.getByRole("button", { name: "Close" }));

    // A local time skipped by a forward clock change is rejected locally.
    const spring = await editModel("spring-model");
    fireEvent.change(spring, { target: { value: "2027-03-14T02:30" } });
    fireEvent.change(screen.getByLabelText(/^Context limit/), {
      target: { value: "10003" },
    });
    save();
    await new Promise((done) => setTimeout(done, 0));
    expect(screen.getByRole("alert").textContent).toContain(
      "The time in Retirement does not exist on this date in your local time zone. Choose another time.",
    );
    expect(saved()).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await new Promise((done) => setTimeout(done, 0));

    // A repeated hour without a saved instant is rejected instead of guessed.
    fireEvent.click(screen.getByRole("button", { name: "+ Update model" }));
    fireEvent.change(screen.getByLabelText(/^Provider name/), {
      target: { value: "alpha" },
    });
    fireEvent.change(screen.getByLabelText(/^Upstream model ID/), {
      target: { value: "new-model" },
    });
    fireEvent.change(screen.getByLabelText(/^Retirement/), {
      target: { value: "2027-11-07T01:30" },
    });
    save();
    await new Promise((done) => setTimeout(done, 0));
    expect(screen.getByRole("alert").textContent).toContain(
      "The time in Retirement occurs twice on this date in your local time zone. Choose another time.",
    );
    expect(saved()).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await new Promise((done) => setTimeout(done, 0));
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
});

test("the model editor cannot change the provider or ID of a model", async () => {
  const requests = openRetirements({
    "model.list": [{ Provider: "alpha", ID: "fixed-model", Context: 10_002 }],
  });
  await (await request(requests, 0)).release([]);
  openTab(/^Catalog/);
  const input = (name: RegExp) => screen.getByLabelText<HTMLInputElement>(name);

  await editModel("fixed-model");
  expect(input(/^Provider name/).readOnly).toBe(true);
  expect(input(/^Upstream model ID/).readOnly).toBe(true);
  expect(input(/^Context limit/).readOnly).toBe(false);
  expect(document.activeElement).toBe(input(/^Input USD/));
  expect(screen.getByText(/^You are editing an existing model/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Close" }));

  fireEvent.click(screen.getByRole("button", { name: "+ Update model" }));
  expect(input(/^Provider name/).readOnly).toBe(false);
  expect(input(/^Upstream model ID/).readOnly).toBe(false);
  expect(screen.queryByText(/^You are editing an existing model/)).toBeNull();
});
