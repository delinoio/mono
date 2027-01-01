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

const original = {
  Name: "alpha",
  Strategy: "cost",
  Routes: [
    {
      Provider: "north",
      Model: "one",
      Context: 4096,
      Region: "old",
      TimeoutSeconds: 5,
    },
  ],
};

const refreshed = {
  Name: "alpha",
  Strategy: "cost",
  Routes: [
    {
      Provider: "north",
      Model: "one",
      Context: 4096,
      Region: "new",
      TimeoutSeconds: 30,
    },
    { Provider: "south", Model: "plus", Context: 8192 },
  ],
};

test("a refreshed alias change blocks a stale whole-alias write", async () => {
  const saved: Values[] = [];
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
      Permissions: { w: ["view", "manage"] },
    },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "alias.set") {
      saved.push(JSON.parse(inputJson));
      return Response.json(
        { code: "unavailable", requestId: "stale-alias-1" },
        { status: 500 },
      );
    }
    if (action === "alias.list") {
      listCalls += 1;
      if (listCalls === 1)
        return Response.json({ resultJson: JSON.stringify([original]) });
      return secondList;
    }
    return Response.json({ resultJson: JSON.stringify(results[action] ?? []) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for alpha" });

  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(listCalls).toBe(2));

  fireEvent.click(screen.getByRole("button", { name: "Edit alpha" }));
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.change(dialog.getByLabelText("Context limit in tokens"), {
    target: { value: "8192" },
  });

  resolveSecondList(Response.json({ resultJson: JSON.stringify([refreshed]) }));
  const alert = await dialog.findByRole("alert");
  expect(alert.textContent).toContain(
    "This alias changed after you opened the editor. Close and reopen Edit to review the current settings.",
  );
  const bind = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Bind alias",
  });
  expect(bind.disabled).toBe(true);
  fireEvent.click(bind);
  fireEvent.submit(
    dialog.getByLabelText("Context limit in tokens").closest("form")!,
  );
  expect(saved).toHaveLength(0);

  fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  fireEvent.click(screen.getByRole("button", { name: "Edit alpha" }));
  const reopened = within(screen.getByRole("dialog"));
  expect(reopened.getByRole("group", { name: "2 · Fallback" })).toBeTruthy();
  fireEvent.change(reopened.getAllByLabelText("Context limit in tokens")[0], {
    target: { value: "8192" },
  });
  fireEvent.click(reopened.getByRole("button", { name: "Bind alias" }));
  await waitFor(() => expect(saved).toHaveLength(1));
  expect(saved[0]).toEqual({
    Name: "alpha",
    Strategy: "cost",
    Routes: [
      {
        Provider: "north",
        Model: "one",
        Context: 8192,
        Region: "new",
        TimeoutSeconds: 30,
      },
      { Provider: "south", Model: "plus", Context: 8192 },
    ],
  });
});
