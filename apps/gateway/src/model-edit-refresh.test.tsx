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
  window.localStorage.clear();
  rs.restoreAllMocks();
});

test("a refresh that removes the edited catalog model disables its open edit form", async () => {
  const submitted: Values[] = [];
  const initial = [
    { Provider: "north", ID: "alpha", Context: 8192, Stale: false },
    { Provider: "north", ID: "bravo", Context: 8192, Stale: false },
  ];
  const refreshed = [
    { Provider: "north", ID: "bravo", Context: 8192, Stale: false },
  ];
  let listCalls = 0;
  let resolveSecondList!: (response: Response) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  const secondList = new Promise<Response>((resolve) => {
    resolveSecondList = resolve;
  });
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "manage", "manage_keys"] },
    },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "model.set") {
      submitted.push(JSON.parse(inputJson));
      return Response.json(
        { code: "internal", requestId: "stale-model-edit-1" },
        { status: 500 },
      );
    }
    if (action === "model.list") {
      listCalls += 1;
      if (listCalls === 1)
        return Response.json({ resultJson: JSON.stringify(initial) });
      return secondList;
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models");
  render(<Console />);
  await screen.findByRole("region", { name: "Models table" });

  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(listCalls).toBe(2));

  fireEvent.click(
    screen.getByRole("button", { name: "Edit alpha from north" }),
  );
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.change(dialog.getByLabelText(/Context limit/), {
    target: { value: "4096" },
  });

  resolveSecondList(Response.json({ resultJson: JSON.stringify(refreshed) }));
  const alert = await dialog.findByRole("alert");
  expect(alert.textContent).toBe(
    "This model is no longer in the catalog. Close this form and use “+ Update model” to review the change before adding a model.",
  );
  const submit = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Update model",
  });
  expect(submit.disabled).toBe(true);
  fireEvent.click(submit);
  fireEvent.submit(dialog.getByLabelText(/Context limit/).closest("form")!);
  expect(submitted).toEqual([]);
});
