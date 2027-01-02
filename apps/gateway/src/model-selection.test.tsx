// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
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

/** Opens the Catalog with one model of each of two providers. */
async function openCatalog(
  providers = ["a", "b"],
  ids = ["m1", "m2"],
  catalog: Values[] = [
    { Provider: providers[0], ID: ids[0] },
    { Provider: providers[1], ID: ids[1] },
  ],
  compareReply: Promise<void> = Promise.resolve(),
  permissions: string[] = ["view"],
  compareStatus = 200,
) {
  const compared: Values[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: permissions },
    },
    "model.review": [],
    "model.list": catalog,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "model.compare") {
      compared.push(JSON.parse(inputJson));
      await compareReply;
      if (compareStatus >= 400) {
        return Response.json(
          { code: "internal", requestId: "compare-request-1" },
          { status: compareStatus },
        );
      }
    }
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

test("the catalog displays positive token prices below the usual precision", async () => {
  await openCatalog(
    ["a", "b"],
    ["small", "boundary"],
    [
      {
        Provider: "a",
        ID: "small",
        InputUSD: "0.00000000002",
        OutputUSD: "0.00000000004",
      },
      {
        Provider: "b",
        ID: "boundary",
        InputUSD: "0.000000000000000000000001",
        OutputUSD: "0",
      },
    ],
  );

  const small = within(screen.getByRole("row", { name: /small/ }));
  expect(small.getByRole("cell", { name: "$0.00002" })).toBeTruthy();
  expect(small.getByRole("cell", { name: "$0.00004" })).toBeTruthy();

  const boundary = within(screen.getByRole("row", { name: /boundary/ }));
  expect(
    boundary.getByRole("cell", { name: "$0.000000000000000001" }),
  ).toBeTruthy();
  expect(boundary.getByRole("cell", { name: "$0.00" })).toBeTruthy();
});

test("the header checkbox keeps and compares hidden selections", async () => {
  const compared = await openCatalog();
  fireEvent.click(box("Select m1 from a for comparison"));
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

test("comparison selection stays within the 32-model API limit", async () => {
  const models = Array.from({ length: 33 }, (_, index) => ({
    Provider: "provider",
    ID: `m${index + 1}`,
  }));
  const compared = await openCatalog(
    models.map((model) => model.Provider),
    models.map((model) => model.ID),
    models,
  );

  fireEvent.click(header());
  selected(33);
  const compare = screen.getByRole<HTMLButtonElement>("button", {
    name: "Compare selected (33)",
  });
  expect(compare.disabled).toBe(true);
  expect(screen.getByText("Select up to 32 models to compare.")).toBeTruthy();

  fireEvent.click(box("Select m33 from provider for comparison"));
  selected(32);
  expect(compare.disabled).toBe(false);
  fireEvent.click(compare);
  await waitFor(() => expect(compared).toHaveLength(1));
  expect(compared[0].Models).toHaveLength(32);
});

test("clearing the header checkbox clears only the visible rows", async () => {
  await openCatalog();
  fireEvent.click(header());
  selected(2);
  filterProvider("b");

  fireEvent.click(header());
  selected(1);
  expect(box("Select m2 from b for comparison").checked).toBe(false);
  filterProvider("");
  expect(box("Select m1 from a for comparison").checked).toBe(true);
});

test("the header checkbox without visible rows changes nothing", async () => {
  await openCatalog();
  fireEvent.click(box("Select m1 from a for comparison"));
  fireEvent.change(screen.getByRole("searchbox", { name: "Filter models" }), {
    target: { value: "no such model" },
  });

  fireEvent.click(header());
  selected(1);
  expect(header().checked).toBe(false);
});

test("Clear removes hidden selections and a row changes only itself", async () => {
  await openCatalog();
  fireEvent.click(box("Select m1 from a for comparison"));
  filterProvider("b");
  fireEvent.click(box("Select m2 from b for comparison"));
  selected(2);

  fireEvent.click(screen.getByRole("button", { name: "Clear" }));
  filterProvider("");
  expect(box("Select m1 from a for comparison").checked).toBe(false);
  expect(box("Select m2 from b for comparison").checked).toBe(false);
});

test("Clear moves focus from the removed button to the catalog filter", async () => {
  await openCatalog();
  const selectAll = header();
  selectAll.focus();
  fireEvent.click(selectAll);
  selected(2);
  const compare = screen.getByRole("button", { name: "Compare selected (2)" });
  compare.focus();
  fireEvent.click(compare);
  const dialog = within(
    await screen.findByRole("dialog", { name: "Compare models" }),
  );
  fireEvent.click(dialog.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(document.activeElement).toBe(compare);

  const clear = screen.getByRole("button", { name: "Clear" });
  clear.focus();
  expect(document.activeElement).toBe(clear);
  fireEvent.click(clear);

  expect(screen.queryByText("2 selected")).toBeNull();
  expect(document.activeElement).toBe(
    screen.getByRole("searchbox", { name: "Filter models" }),
  );
});

test("Clear removes the comparison failure and its request ID", async () => {
  await openCatalog(
    ["a", "b"],
    ["m1", "m2"],
    undefined,
    undefined,
    undefined,
    500,
  );
  fireEvent.click(header());
  fireEvent.click(screen.getByRole("button", { name: "Compare selected (2)" }));

  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toContain("Request ID compare-request-1");

  fireEvent.click(screen.getByRole("button", { name: "Clear" }));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText("2 selected")).toBeNull();
});

test("unchecking the last selected model removes the comparison failure", async () => {
  await openCatalog(
    ["a", "b"],
    ["m1", "m2"],
    undefined,
    undefined,
    undefined,
    500,
  );
  fireEvent.click(header());
  fireEvent.click(screen.getByRole("button", { name: "Compare selected (2)" }));
  await screen.findByRole("alert");

  fireEvent.click(box("Select m1 from a for comparison"));
  fireEvent.click(box("Select m2 from b for comparison"));
  expect(screen.queryByRole("alert")).toBeNull();
});

test("the provider filter can select a provider named all", async () => {
  await openCatalog(["all", "qa-dry"]);
  const select = screen.getByRole<HTMLSelectElement>("combobox", {
    name: "Filter by provider",
  });
  // The label of an option is unique even when two values are not.
  const choose = (label: string) =>
    fireEvent.change(select, {
      target: {
        value: screen.getByRole<HTMLOptionElement>("option", { name: label })
          .value,
      },
    });
  const shown = () =>
    Array.from(
      document.querySelectorAll("tbody .cell-strong"),
      (cell) => cell.textContent,
    );

  choose("all");
  expect(shown()).toEqual(["m1"]);
  choose("qa-dry");
  expect(shown()).toEqual(["m2"]);
  choose("All providers");
  expect(shown()).toEqual(["m1", "m2"]);
});

test("control names tell apart one model of two providers", async () => {
  await openCatalog(["a", "b"], ["m1", "m1"]);
  for (const provider of ["a", "b"]) {
    const row = box(`Select m1 from ${provider} for comparison`).closest("tr")!;
    expect(row.textContent).toContain(provider);
    expect(
      within(row).getByRole("button", { name: `Inspect m1 from ${provider}` }),
    ).toBeTruthy();
  }
});

test("a comparison that settles after leaving Models opens nothing", async () => {
  let reply!: () => void;
  const compared = await openCatalog(
    ["a", "b"],
    ["m1", "m2"],
    undefined,
    new Promise<void>((resolve) => {
      reply = resolve;
    }),
  );
  fireEvent.click(header());
  fireEvent.click(screen.getByRole("button", { name: "Compare selected (2)" }));
  await waitFor(() => expect(compared).toHaveLength(1));

  fireEvent.click(screen.getByRole("button", { name: "Aliases" }));
  await screen.findByRole("heading", { name: "Aliases" });
  reply();
  // Let the reply of the comparison settle.
  await new Promise((resolve) => setTimeout(resolve, 50));
  expect(document.querySelector("dialog")).toBeNull();
  expect(screen.queryByText("Compare models")).toBeNull();
});

test("a comparison that settles after opening a model edit keeps the edit", async () => {
  let reply!: () => void;
  const compared = await openCatalog(
    ["a", "b"],
    ["m1", "m2"],
    undefined,
    new Promise<void>((resolve) => {
      reply = resolve;
    }),
    ["view", "manage"],
  );
  fireEvent.click(header());
  fireEvent.click(screen.getByRole("button", { name: "Compare selected (2)" }));
  await waitFor(() => expect(compared).toHaveLength(1));

  fireEvent.click(screen.getByRole("button", { name: "Edit m1 from a" }));
  const dialog = within(screen.getByRole("dialog"));
  const limit = dialog.getByLabelText<HTMLInputElement>(/^Context limit/);
  fireEvent.change(limit, { target: { value: "888" } });

  reply();
  // Let the reply of the comparison settle.
  await new Promise((resolve) => setTimeout(resolve, 50));
  expect(dialog.getByRole("heading", { name: "Update model" })).toBeTruthy();
  expect(dialog.getByLabelText<HTMLInputElement>(/^Context limit/).value).toBe(
    "888",
  );
  expect(screen.queryByText("Compare models")).toBeNull();
});

test("a filtered catalog row shows the capability responsible for its match", async () => {
  await openCatalog(
    ["provider"],
    ["m"],
    [
      {
        Provider: "provider",
        ID: "m",
        Features: ["a", "b", "c", "d", "needle"],
      },
    ],
  );
  const row = () =>
    screen
      .getByRole("checkbox", {
        name: "Select m from provider for comparison",
      })
      .closest("tr")!;

  expect(within(row()).queryByText("needle")).toBeNull();
  expect(within(row()).getByText("+1")).toBeTruthy();

  fireEvent.change(screen.getByRole("searchbox", { name: "Filter models" }), {
    target: { value: "needle" },
  });
  expect(within(row()).getByText("needle")).toBeTruthy();
  expect(within(row()).getByText("+1")).toBeTruthy();
});

test("closing a comparison result returns focus to Compare selected", async () => {
  let reply!: () => void;
  const compared = await openCatalog(
    ["a", "b"],
    ["m1", "m2"],
    undefined,
    new Promise<void>((resolve) => {
      reply = resolve;
    }),
    ["view", "manage"],
  );
  fireEvent.click(box("Select m1 from a for comparison"));
  fireEvent.click(box("Select m2 from b for comparison"));
  await waitFor(() =>
    expect(document.activeElement).toBe(document.getElementById("title")),
  );
  const compare = screen.getByRole<HTMLButtonElement>("button", {
    name: "Compare selected (2)",
  });
  compare.focus();
  expect(document.activeElement).toBe(compare);

  fireEvent.click(compare);
  await waitFor(() => expect(compared).toHaveLength(1));
  expect(compare.disabled).toBe(false);
  expect(compare.getAttribute("aria-disabled")).toBe("true");
  expect(document.activeElement).toBe(compare);

  reply();
  const dialog = await screen.findByRole<HTMLDialogElement>("dialog", {
    name: "Compare models",
  });
  const close = within(dialog).getByRole("button", { name: "Close" });
  await waitFor(() => expect(document.activeElement).toBe(close));
  // The browser closes a dialog on Escape after an unprevented cancel event.
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(
    true,
  );
  dialog.close();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(compare.getAttribute("aria-disabled")).toBe("false");
  expect(document.activeElement).toBe(compare);

  const edit = screen.getByRole("button", { name: "Edit m1 from a" });
  edit.focus();
  fireEvent.click(edit);
  const editDialog = await screen.findByRole<HTMLDialogElement>("dialog", {
    name: "Update model",
  });
  await waitFor(() =>
    expect(editDialog.contains(document.activeElement)).toBe(true),
  );
  fireEvent.click(within(editDialog).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(document.activeElement).toBe(edit);
});

test("a catalog refresh drops a selected model that the catalog removed", async () => {
  const catalog = [
    { Provider: "a", ID: "m1" },
    { Provider: "b", ID: "m2" },
    { Provider: "c", ID: "m3" },
  ];
  const compared = await openCatalog(["a", "b"], ["m1", "m2"], catalog);
  fireEvent.click(box("Select m1 from a for comparison"));
  fireEvent.click(box("Select m2 from b for comparison"));
  selected(2);
  // A filter hides m2, which the refresh keeps, and m1 is gone for good.
  filterProvider("c");
  catalog.shift();
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => selected(1));

  fireEvent.click(box("Select m3 from c for comparison"));
  selected(2);
  fireEvent.click(screen.getByRole("button", { name: "Compare selected (2)" }));
  await waitFor(() => expect(compared).toHaveLength(1));
  expect(compared[0].Models).toEqual([
    { Provider: "b", ID: "m2" },
    { Provider: "c", ID: "m3" },
  ]);
});
