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

/** A stored route. The model names its listed position. */
function route(Model: string, extra: Values = {}): Values {
  return {
    Provider: "p",
    Key: "",
    Model,
    Priority: 0,
    KeyPriority: 0,
    Weight: 0,
    ...extra,
  };
}

/** Signs in on Aliases with one alias. The calls record each `alias.set`. */
async function openAliases(Routes: Values[]) {
  const saved: Values[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "manage"] },
    },
    "alias.list": [{ Name: "coding", Routes }],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "alias.set") saved.push(JSON.parse(inputJson));
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  const list = await screen.findByRole("list", { name: "Routes for coding" });
  return { list, saved };
}

/** The label and model of each step of the route chain of one alias. */
async function chain(Routes: Values[]) {
  const { list } = await openAliases(Routes);
  return within(list)
    .getAllByRole("listitem")
    .map((step) => [
      step.querySelector(".badge")!.textContent,
      step.querySelector(".cell-strong")!.textContent,
    ]);
}

test("the route with the lower Priority is the primary route", async () => {
  expect(
    await chain([
      route("a", { Priority: 2 }),
      route("b", { Priority: 1, KeyPriority: 3 }),
    ]),
  ).toEqual([
    ["1 · Primary", "p / b"],
    ["2 · Fallback", "p / a"],
  ]);
});

test("KeyPriority orders routes of the same Priority", async () => {
  expect(await chain([route("a", { KeyPriority: 1 }), route("b")])).toEqual([
    ["1 · Primary", "p / b"],
    ["2 · Fallback", "p / a"],
  ]);
});

test("routes with the same priorities keep their listed order", async () => {
  expect(await chain([route("a"), route("b")])).toEqual([
    ["1 · Primary", "p / a"],
    ["2 · Fallback", "p / b"],
  ]);
});

test("a weighted tier keeps listed order and follows earlier priorities", async () => {
  expect(
    await chain([
      route("a", { Priority: 2 }),
      route("b", { Priority: 1, Weight: 3 }),
      route("c", { Priority: 1, Weight: 5 }),
    ]),
  ).toEqual([
    ["3 weight", "p / b"],
    ["5 weight", "p / c"],
    ["3 · Fallback", "p / a"],
  ]);
});

test("routes in a weighted priority tier show their effective weights", async () => {
  expect(
    await chain([
      route("a", { Weight: 0 }),
      route("b", { Weight: 6 }),
      route("c", { Priority: 1 }),
    ]),
  ).toEqual([
    ["1 weight", "p / a"],
    ["6 weight", "p / b"],
    ["3 · Fallback", "p / c"],
  ]);
});

/** The label of each route in the edit form, in the listed order. */
async function editLabels(Routes: Values[]) {
  const { saved } = await openAliases(Routes);
  fireEvent.click(screen.getByRole("button", { name: "Edit coding" }));
  const dialog = within(screen.getByRole("dialog"));
  const labels = () =>
    dialog
      .getAllByRole("group")
      .map((card) => card.querySelector(".badge")!.textContent);
  return { dialog, labels, saved };
}

test("the edit form labels the routes in the order the gateway tries them", async () => {
  const { dialog, labels } = await editLabels([
    route("a", { Priority: 4 }),
    route("b", { Priority: 1 }),
  ]);
  expect(
    dialog
      .getAllByLabelText("Upstream model")
      .map((m) => (m as HTMLInputElement).value),
  ).toEqual(["a", "b"]);
  expect(labels()).toEqual(["2 · Fallback", "1 · Primary"]);
  expect(dialog.getByRole("group", { name: "1 · Primary" })).toBeTruthy();
  expect(dialog.getByRole("group", { name: "2 · Fallback" })).toBeTruthy();

  // The label follows the Priority that the operator types.
  fireEvent.change(
    dialog.getAllByLabelText("Priority, lower runs first (optional)")[1],
    {
      target: { value: "9" },
    },
  );
  expect(labels()).toEqual(["1 · Primary", "2 · Fallback"]);
  expect(dialog.getByRole("group", { name: "1 · Primary" })).toBeTruthy();
  expect(dialog.getByRole("group", { name: "2 · Fallback" })).toBeTruthy();
});

test("the edit form names weighted candidates by tier and effective weight", async () => {
  const { dialog, labels } = await editLabels([
    route("primary"),
    route("a", { Priority: 1, Weight: 0 }),
    route("b", { Priority: 1, Weight: 6 }),
    route("c", { Priority: 2, Weight: 1 }),
    route("d", { Priority: 2, Weight: 6 }),
    route("fallback", { Priority: 3 }),
  ]);
  expect(labels()).toEqual([
    "1 · Primary",
    "1 weight",
    "6 weight",
    "1 weight",
    "6 weight",
    "6 · Fallback",
  ]);
  expect(
    dialog.getByRole("group", {
      name: "Priority tier 2, listed candidate 1, weight 1",
    }),
  ).toBeTruthy();
  expect(
    dialog.getByRole("group", {
      name: "Priority tier 2, listed candidate 2, weight 6",
    }),
  ).toBeTruthy();
  expect(dialog.getByRole("group", { name: "1 · Primary" })).toBeTruthy();
  expect(
    dialog.getByRole("group", {
      name: "Priority tier 3, listed candidate 1, weight 1",
    }),
  ).toBeTruthy();
  expect(
    dialog.getByRole("group", {
      name: "Priority tier 3, listed candidate 2, weight 6",
    }),
  ).toBeTruthy();
  expect(dialog.getByRole("group", { name: "6 · Fallback" })).toBeTruthy();
});

test("moving a weighted candidate updates its unique group name", async () => {
  const { dialog } = await editLabels([
    route("primary"),
    route("a", { Priority: 1, Weight: 1 }),
    route("b", { Priority: 1, Weight: 6 }),
  ]);
  fireEvent.click(
    within(
      dialog.getByRole("group", {
        name: "Priority tier 2, listed candidate 2, weight 6",
      }),
    ).getByRole("button", { name: "Move up" }),
  );

  expect(
    dialog.getByRole("group", {
      name: "Priority tier 2, listed candidate 1, weight 6",
    }),
  ).toBeTruthy();
  expect(
    dialog.getByRole("group", {
      name: "Priority tier 2, listed candidate 2, weight 1",
    }),
  ).toBeTruthy();
  expect(
    dialog
      .getAllByLabelText("Upstream model")
      .map((model) => (model as HTMLInputElement).value),
  ).toEqual(["primary", "b", "a"]);
});

test("the edit form shows Priority and Key priority and submits them", async () => {
  const { dialog, saved } = await editLabels([
    route("a", { Priority: 4, KeyPriority: 2 }),
    route("b", { Priority: 1 }),
  ]);
  const priority = dialog.getAllByLabelText(
    "Priority, lower runs first (optional)",
  ) as HTMLInputElement[];
  const keyPriority = dialog.getAllByLabelText(
    "Key priority, lower runs first (optional)",
  ) as HTMLInputElement[];
  expect(priority.map((input) => input.value)).toEqual(["4", "1"]);
  expect(keyPriority.map((input) => input.value)).toEqual(["2", "0"]);

  fireEvent.change(priority[0], { target: { value: "0" } });
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  await waitFor(() => expect(saved).toHaveLength(1));
  expect(
    (saved[0].Routes as Values[]).map(({ Priority, KeyPriority }) => [
      Priority,
      KeyPriority,
    ]),
  ).toEqual([
    [0, 2],
    [1, 0],
  ]);
});

test("a Priority that is not a whole number is not submitted", async () => {
  const { dialog, saved } = await editLabels([route("a"), route("b")]);
  fireEvent.change(
    dialog.getAllByLabelText("Priority, lower runs first (optional)")[1],
    { target: { value: "1.5" } },
  );
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  expect(dialog.getByRole("alert").textContent).toBe(
    "Enter a whole number for Priority in route 2.",
  );
  expect(saved).toHaveLength(0);
});

test("a Priority fraction below number precision is not submitted and keeps the value", async () => {
  const { dialog, saved } = await editLabels([route("a"), route("b")]);
  const priority = dialog.getAllByLabelText(
    "Priority, lower runs first (optional)",
  )[1] as HTMLInputElement;
  const value = "3.00000000000000001";
  fireEvent.change(priority, { target: { value } });
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  expect(dialog.getByRole("alert").textContent).toBe(
    "Enter a whole number for Priority in route 2.",
  );
  expect(priority.value).toBe(value);
  expect(saved).toHaveLength(0);

  // Correcting the value allows the submission.
  fireEvent.change(priority, { target: { value: "3" } });
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  await waitFor(() => expect(saved).toHaveLength(1));
  expect((saved[0].Routes as Values[]).map((route) => route.Priority)).toEqual([
    0, 3,
  ]);
});

test("a Key priority fraction below number precision is not submitted and keeps the value", async () => {
  const { dialog, saved } = await editLabels([route("a"), route("b")]);
  const keyPriority = dialog.getAllByLabelText(
    "Key priority, lower runs first (optional)",
  )[1] as HTMLInputElement;
  const value = "3.00000000000000001";
  fireEvent.change(keyPriority, { target: { value } });
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  expect(dialog.getByRole("alert").textContent).toBe(
    "Enter a whole number for Key priority in route 2.",
  );
  expect(keyPriority.value).toBe(value);
  expect(saved).toHaveLength(0);
});
