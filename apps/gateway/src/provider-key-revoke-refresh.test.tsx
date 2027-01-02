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

const never = "0001-01-01T00:00:00Z";

function key(Name: string, Provider: string): Values {
  return {
    Name,
    Provider,
    Status: {
      Mask: "********",
      LastAttempt: never,
      LastSuccess: never,
      Verified: false,
    },
    Block: null,
  };
}

function providerSelect() {
  return screen.getByRole<HTMLSelectElement>("combobox", {
    name: "Filter by provider",
  });
}

function shownKeys() {
  const table = screen.getByRole("region", { name: "Provider keys table" });
  const names = Array.from(
    table.querySelectorAll("tbody .cell-strong"),
    (cell) => cell.textContent,
  );
  expect(screen.getByText(/^\d+ credentials?$/).textContent).toBe(
    `${names.length} ${names.length === 1 ? "credential" : "credentials"}`,
  );
  return names;
}

test("a refresh that removes the selected provider key disables its open revoke form", async () => {
  const revoked: Values[] = [];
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
    if (action === "credential.list") {
      listCalls += 1;
      if (listCalls === 1)
        return Response.json({
          resultJson: JSON.stringify([
            key("daily", "north"),
            key("other", "south"),
          ]),
        });
      return secondList;
    }
    if (action === "credential.revoke") {
      revoked.push(JSON.parse(inputJson));
      return Response.json(
        { code: "invalid_argument", requestId: "stale-revoke-1" },
        { status: 400 },
      );
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/provider-keys");
  render(<Console />);
  await screen.findByRole("region", { name: "Provider keys table" });

  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(listCalls).toBe(2));

  const row = screen.getByText("daily").closest("tr")!;
  fireEvent.click(within(row).getByRole("button", { name: "Revoke daily" }));
  const dialog = within(screen.getByRole("dialog"));
  const name = dialog.getByLabelText<HTMLInputElement>("Name");
  expect(name.value).toBe("daily");
  expect(name.readOnly).toBe(true);
  fireEvent.click(dialog.getByRole("checkbox"));

  resolveSecondList(
    Response.json({
      resultJson: JSON.stringify([key("other", "south")]),
    }),
  );
  const alert = await dialog.findByRole("alert");
  expect(alert.textContent).toBe(
    "The selected provider key is no longer available in the current list. Close this form and open it again from a listed key.",
  );
  const submit = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Revoke provider key",
  });
  expect(submit.disabled).toBe(true);
  fireEvent.click(submit);
  fireEvent.submit(dialog.getByLabelText("Name").closest("form")!);
  expect(revoked).toEqual([]);
});

test("a failed refresh after a confirmed revoke removes the key locally and resets the provider filter", async () => {
  let listCalls = 0;
  let revocations = 0;
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "manage_keys"] },
    },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "credential.list") {
      listCalls += 1;
      if (listCalls === 1)
        return Response.json({
          resultJson: JSON.stringify([
            key("daily", "north"),
            key("nightly", "south"),
          ]),
        });
      if (listCalls === 2)
        return Response.json(
          { code: "internal", requestId: "refresh-failed-1" },
          { status: 500 },
        );
      return Response.json({
        resultJson: JSON.stringify([key("nightly", "south")]),
      });
    }
    if (action === "credential.revoke") {
      revocations += 1;
      return Response.json({ resultJson: JSON.stringify(true) });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/provider-keys");
  render(<Console />);
  await screen.findByRole("region", { name: "Provider keys table" });

  fireEvent.change(providerSelect(), { target: { value: "north" } });
  expect(shownKeys()).toEqual(["daily"]);

  fireEvent.click(screen.getByRole("button", { name: "Revoke daily" }));
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.click(dialog.getByRole("checkbox"));
  fireEvent.submit(dialog.getByLabelText("Name").closest("form")!);

  await waitFor(() => expect(revocations).toBe(1));
  await waitFor(() => expect(listCalls).toBe(2));
  await screen.findByText("Stale data. Refresh to check for changes.");
  const alert = screen.getByRole("alert");
  expect(alert.textContent).toContain("Request failed.");
  expect(alert.textContent).toContain("refresh-failed-1");

  const result = within(screen.getByRole("dialog"));
  fireEvent.click(result.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  expect(providerSelect().value).toBe("");
  expect(shownKeys()).toEqual(["nightly"]);
  expect(
    screen.getByText("Active credentials").closest("article")!.textContent,
  ).toBe("Active credentials1None in cooldown");
  expect(screen.queryByRole("button", { name: "Revoke daily" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Rotate daily" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Inspect daily" })).toBeNull();
  expect(
    screen.getByText("Stale data. Refresh to check for changes."),
  ).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(listCalls).toBe(3));
  await screen.findByText(/^Updated /);
  expect(providerSelect().value).toBe("");
  expect(shownKeys()).toEqual(["nightly"]);
  expect(
    screen.queryByText("Stale data. Refresh to check for changes."),
  ).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
});
