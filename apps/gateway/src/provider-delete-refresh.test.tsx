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

test("a refresh that replaces the provider under the open Delete form blocks the stale deletion", async () => {
  const deletions: Values[] = [];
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
      Permissions: { w: ["view", "manage_keys"] },
    },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "provider.list") {
      listCalls += 1;
      if (listCalls === 1)
        return Response.json({
          resultJson: JSON.stringify([
            {
              Name: "north",
              Mock: true,
              Steps: [{ Status: 200, Body: "ok" }],
            },
          ]),
        });
      return secondList;
    }
    if (action === "provider.delete") {
      deletions.push(JSON.parse(inputJson));
      return Response.json(
        { code: "unavailable", requestId: "stale-provider-delete-1" },
        { status: 503 },
      );
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/providers");
  render(<Console />);
  await screen.findByRole("heading", { name: "north" });

  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(listCalls).toBe(2));

  const card = screen
    .getByRole("heading", { name: "north" })
    .closest("article")!;
  fireEvent.click(within(card).getByRole("button", { name: "Delete" }));
  const dialog = within(screen.getByRole("dialog"));
  const name = dialog.getByLabelText<HTMLInputElement>("Name");
  expect(name.value).toBe("north");
  expect(name.readOnly).toBe(true);
  const confirmation = dialog.getByRole<HTMLInputElement>("checkbox", {
    name: "Remove this provider",
  });
  fireEvent.click(confirmation);
  expect(confirmation.checked).toBe(true);

  resolveSecondList(
    Response.json({
      resultJson: JSON.stringify([
        {
          Name: "north",
          BaseURL: "https://api.example.org/v1",
          RequiresKey: true,
        },
      ]),
    }),
  );
  const alert = await dialog.findByRole("alert");
  expect(alert.textContent).toBe(
    "The selected provider changed or is no longer in the current list. Close this form and open Delete again to review the current provider before deleting it.",
  );
  const submit = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Delete provider",
  });
  expect(submit.disabled).toBe(true);
  fireEvent.click(submit);
  fireEvent.submit(dialog.getByLabelText("Name").closest("form")!);
  expect(deletions).toEqual([]);

  fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  const updatedCard = screen
    .getByRole("heading", { name: "north" })
    .closest("article")!;
  fireEvent.click(within(updatedCard).getByRole("button", { name: "Delete" }));
  const reopened = within(screen.getByRole("dialog"));
  const reopenedConfirmation = reopened.getByRole<HTMLInputElement>(
    "checkbox",
    { name: "Remove this provider" },
  );
  expect(reopenedConfirmation.checked).toBe(false);
  expect(reopened.queryByRole("alert")).toBeNull();
  fireEvent.click(reopenedConfirmation);
  fireEvent.click(reopened.getByRole("button", { name: "Delete provider" }));
  await waitFor(() => expect(deletions).toEqual([{ Name: "north" }]));
});
