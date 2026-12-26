// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const models = [
  { Provider: "a", ID: "alpha" },
  { Provider: "b", ID: "beta" },
];

function openModels() {
  const requests: Values[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson);
    let result: unknown = [];
    if (action === "identity.list")
      result = {
        Actor: "owner",
        Workspaces: [{ ID: "w", Name: "Workspace one" }],
        Permissions: { w: ["view"] },
      };
    if (action === "model.list") result = models;
    if (action === "model.retirements") {
      requests.push(input);
      result = models
        .filter((model) => !input.Provider || model.Provider === input.Provider)
        .map((Model) => ({ Model }));
    }
    return Response.json({ resultJson: JSON.stringify(result) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models");
  render(<Console />);
  return requests;
}

function openTab(name: RegExp) {
  fireEvent.click(screen.getByRole("tab", { name }));
}

async function filterBy(provider: string) {
  openTab(/^Catalog/);
  fireEvent.change(await screen.findByLabelText("Filter by provider"), {
    target: { value: provider },
  });
}

test("retirements follow the provider filter of the catalog", async () => {
  const requests = openModels();
  await screen.findByRole("region", { name: "Models table" });

  await filterBy("a");
  openTab(/^Upcoming retirements/);
  await screen.findByText("a / alpha");
  expect(screen.queryByText("b / beta")).toBeNull();

  await filterBy("all");
  openTab(/^Upcoming retirements/);
  await screen.findByText("b / beta");
  screen.getByText("a / alpha");
  screen.getByText(/Showing all providers\./);

  await filterBy("b");
  openTab(/^Upcoming retirements/);
  await screen.findByText("b / beta");
  expect(screen.queryByText("a / alpha")).toBeNull();
  screen.getByText(/Showing only b, the provider filter/);

  expect(requests.map((input) => input.Provider)).toEqual([
    "a",
    undefined,
    "b",
  ]);
});

test("a window pill refreshes the list for the new window", async () => {
  const requests = openModels();
  await screen.findByRole("region", { name: "Models table" });
  openTab(/^Upcoming retirements/);
  await screen.findByText("a / alpha");
  fireEvent.click(screen.getByRole("button", { name: "90 days" }));
  await waitFor(() =>
    expect(requests.map((input) => input.Days)).toEqual([30, 90]),
  );
  await screen.findByText("a / alpha");
});
