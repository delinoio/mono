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
