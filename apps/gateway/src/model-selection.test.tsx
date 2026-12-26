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

/** Opens the Catalog with one model of each of two providers. */
async function openCatalog() {
  const compared: Values[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view"] },
    },
    "model.list": [
      { Provider: "a", ID: "m1" },
      { Provider: "b", ID: "m2" },
    ],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "model.compare") compared.push(JSON.parse(inputJson));
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models");
  render(<Console />);
  await screen.findByRole("region", { name: "Models table" });
  return compared;
}

function box(name: string) {
  return screen.getByRole<HTMLInputElement>("checkbox", { name });
}

const header = () => box("Select all visible models");

function filterProvider(provider: string) {
  fireEvent.change(
    screen.getByRole("combobox", { name: "Filter by provider" }),
    { target: { value: provider } },
  );
}

function selected(count: number) {
  expect(screen.getByText(`${count} selected`)).toBeTruthy();
}

test("the header checkbox keeps and compares hidden selections", async () => {
  const compared = await openCatalog();
  fireEvent.click(box("Select m1 for comparison"));
  filterProvider("b");
  expect(header().checked).toBe(false);

  fireEvent.click(header());
  expect(header().checked).toBe(true);
  selected(2);
  fireEvent.click(screen.getByRole("button", { name: "Compare selected (2)" }));
  await waitFor(() => expect(compared).toHaveLength(1));
  expect(compared[0].Models).toEqual([
    { Provider: "a", ID: "m1" },
    { Provider: "b", ID: "m2" },
  ]);
});

test("clearing the header checkbox clears only the visible rows", async () => {
  await openCatalog();
  fireEvent.click(header());
  selected(2);
  filterProvider("b");

  fireEvent.click(header());
  selected(1);
  expect(box("Select m2 for comparison").checked).toBe(false);
  filterProvider("all");
  expect(box("Select m1 for comparison").checked).toBe(true);
});

test("the header checkbox without visible rows changes nothing", async () => {
  await openCatalog();
  fireEvent.click(box("Select m1 for comparison"));
  fireEvent.change(screen.getByRole("searchbox", { name: "Filter models" }), {
    target: { value: "no such model" },
  });

  fireEvent.click(header());
  selected(1);
  expect(header().checked).toBe(false);
});

test("Clear removes hidden selections and a row changes only itself", async () => {
  await openCatalog();
  fireEvent.click(box("Select m1 for comparison"));
  filterProvider("b");
  fireEvent.click(box("Select m2 for comparison"));
  selected(2);

  fireEvent.click(screen.getByRole("button", { name: "Clear" }));
  filterProvider("all");
  expect(box("Select m1 for comparison").checked).toBe(false);
  expect(box("Select m2 for comparison").checked).toBe(false);
});
