// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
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

const never = "0001-01-01T00:00:00Z";

function credential(Name: string, QuotaGroup: string): Values {
  return {
    Name,
    Provider: "openai",
    QuotaGroup,
    Status: {
      Mask: "********",
      LastAttempt: never,
      LastSuccess: never,
      Verified: false,
    },
    Block: null,
  };
}

/**
 * Opens Provider keys and holds the second credential.list reply, so the test
 * can inspect a row while a refresh is pending and resolve the reply later.
 */
async function openKeys(initial: Values[]) {
  let calls = 0;
  let release!: (response: Response) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  const pending = new Promise<Response>((resolve) => {
    release = resolve;
  });
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "identity.list") {
      return Response.json({
        resultJson: JSON.stringify({
          Actor: "owner",
          Workspaces: [{ ID: "w", Name: "Workspace one" }],
          Permissions: { w: ["view", "manage_keys"] },
        }),
      });
    }
    if (action === "credential.list") {
      calls += 1;
      if (calls === 1)
        return Response.json({ resultJson: JSON.stringify(initial) });
      return pending;
    }
    return Response.json({ resultJson: JSON.stringify(null) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/provider-keys");
  render(<Console />);
  const table = await screen.findByRole("region", {
    name: "Provider keys table",
  });
  return {
    table,
    refresh: async () => {
      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await waitFor(() => expect(calls).toBe(2));
    },
    resolve: async (rows: Values[]) => {
      await act(async () => {
        release(Response.json({ resultJson: JSON.stringify(rows) }));
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
    },
  };
}

function quotaGroup(dialog: HTMLElement) {
  return within(dialog).getByText("QuotaGroup").nextElementSibling?.textContent;
}

test("an open Provider keys inspector shows refreshed row metadata", async () => {
  const weekly = credential("daily", "weekly");
  const unrelated = credential("other", "monthly");
  const keys = await openKeys([weekly, unrelated]);
  expect(within(keys.table).getByText(/group: weekly/)).toBeTruthy();

  await keys.refresh();
  fireEvent.click(screen.getByRole("button", { name: "Inspect daily" }));
  const dialogElement = screen.getByRole("dialog");
  const dialog = within(dialogElement);
  expect(quotaGroup(dialogElement)).toBe("weekly");

  await keys.resolve([{ ...weekly, QuotaGroup: "annual" }, unrelated]);
  const row = within(keys.table).getByText("daily").closest("tr")!;
  expect(row.textContent).toContain("group: annual");
  expect(quotaGroup(dialogElement)).toBe("annual");

  fireEvent.click(dialog.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  fireEvent.click(screen.getByRole("button", { name: "Inspect daily" }));
  expect(quotaGroup(screen.getByRole("dialog"))).toBe("annual");
});

test("an open Provider keys inspector marks a snapshot dropped by the refreshed list", async () => {
  const weekly = credential("daily", "weekly");
  const unrelated = credential("other", "monthly");
  const keys = await openKeys([weekly, unrelated]);

  await keys.refresh();
  fireEvent.click(screen.getByRole("button", { name: "Inspect daily" }));
  const dialogElement = screen.getByRole("dialog");

  await keys.resolve([unrelated]);
  expect(within(keys.table).queryByText("daily")).toBeNull();
  expect(quotaGroup(dialogElement)).toBe("weekly");
  expect(within(dialogElement).getByRole("status").textContent).toBe(
    "This key is no longer in the current list. Showing an earlier snapshot.",
  );
});
