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

function alias(Name: string, Model: string): Values {
  return {
    Name,
    Routes: [{ Provider: "p", Key: "", Model, Priority: 0, Context: 8192 }],
  };
}

/** Signs in on Aliases with two aliases and opens a form from `open`. */
async function openForm(open: (dialog: HTMLElement) => void) {
  const saved: Values[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "manage"] },
    },
    "alias.list": [alias("testroute", "slow"), alias("beta", "fast")],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "alias.set") saved.push(JSON.parse(inputJson));
    return Response.json({ resultJson: JSON.stringify(results[action] ?? []) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for testroute" });
  open(document.body);
  const dialog = within(screen.getByRole("dialog"));
  return { dialog, saved };
}

const editFirst = () =>
  fireEvent.click(screen.getByRole("button", { name: "Edit testroute" }));
const bindNew = () =>
  fireEvent.click(screen.getByRole("button", { name: "Bind alias" }));

function rename(dialog: ReturnType<typeof within>, name: string) {
  fireEvent.change(dialog.getByLabelText("Alias name"), {
    target: { value: name },
  });
}

test("renaming an alias to another one asks before it replaces that alias", async () => {
  const { dialog, saved } = await openForm(editFirst);
  rename(dialog, "beta");
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));

  expect(saved).toHaveLength(0);
  expect(dialog.getByRole("alert").textContent).toContain(
    "An alias named beta already exists.",
  );
  fireEvent.click(dialog.getByRole("button", { name: "Replace alias" }));
  await waitFor(() => expect(saved).toHaveLength(1));
  expect(saved[0].Name).toBe("beta");
  expect((saved[0].Routes as Values[])[0].Model).toBe("slow");
});

test("changing the name again withdraws the warning", async () => {
  const { dialog, saved } = await openForm(editFirst);
  rename(dialog, "beta");
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  expect(dialog.getByRole("button", { name: "Replace alias" })).toBeTruthy();

  rename(dialog, "gamma");
  expect(dialog.queryByRole("alert")).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  await waitFor(() => expect(saved).toHaveLength(1));
  expect(saved[0].Name).toBe("gamma");
});

test("returning to the warned name after another name asks again", async () => {
  const { dialog, saved } = await openForm(editFirst);
  rename(dialog, "beta");
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  expect(dialog.getByRole("button", { name: "Replace alias" })).toBeTruthy();

  rename(dialog, "gamma");
  rename(dialog, "beta");
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  expect(saved).toHaveLength(0);
  expect(dialog.getByRole("alert").textContent).toContain(
    "An alias named beta already exists.",
  );
});

test("editing an alias under its own name needs no confirmation", async () => {
  const { dialog, saved } = await openForm(editFirst);
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  await waitFor(() => expect(saved).toHaveLength(1));
  expect(saved[0].Name).toBe("testroute");
});

test("a new alias with the name of an existing one asks first", async () => {
  const { dialog, saved } = await openForm(bindNew);
  rename(dialog, "beta");
  fireEvent.change(dialog.getByLabelText("Provider name"), {
    target: { value: "p" },
  });
  fireEvent.change(dialog.getByLabelText("Upstream model"), {
    target: { value: "m" },
  });
  fireEvent.click(dialog.getByRole("button", { name: "Bind alias" }));
  expect(saved).toHaveLength(0);
  expect(dialog.getByRole("button", { name: "Replace alias" })).toBeTruthy();
});
