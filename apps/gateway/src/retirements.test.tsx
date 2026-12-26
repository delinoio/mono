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

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

interface Held {
  input: Values;
  /** Answers the request with the rows of the named models, or fails it. */
  release: (models: string[] | Error) => Promise<void>;
}

/**
 * Signs in as an owner on the retirements tab. Each `model.retirements` request
 * stays pending until the test releases it.
 */
function openRetirements() {
  const requests: Held[] = [];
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
  };
  rs.spyOn(globalThis, "fetch").mockImplementation((_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const reply = (result: unknown) =>
      Response.json({ resultJson: JSON.stringify(result ?? null) });
    if (action !== "model.retirements") {
      return Promise.resolve(reply(results[action] ?? []));
    }
    return new Promise<Response>((resolve) => {
      requests.push({
        input: JSON.parse(inputJson) as Values,
        release: (models) =>
          act(async () => {
            resolve(
              models instanceof Error
                ? Response.json({ code: "internal" }, { status: 500 })
                : reply(
                    models.map((ID) => ({
                      Model: {
                        Provider: "alpha",
                        ID,
                        RetiresAt: "2027-01-01T00:00:00Z",
                      },
                    })),
                  ),
            );
            // Lets the console read the response body and render it.
            await new Promise((done) => setTimeout(done, 0));
          }),
      });
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models/retirements");
  render(<Console />);
  return requests;
}

/** Returns the request with the given number, once the console has sent it. */
async function request(requests: Held[], number: number) {
  await expect.poll(() => requests.length).toBeGreaterThan(number);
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
  expect(checking()).toBeTruthy();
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
