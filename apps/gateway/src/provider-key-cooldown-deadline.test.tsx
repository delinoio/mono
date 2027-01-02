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

const never = "0001-01-01T00:00:00Z";

function throttled(Name: string, Until: string): Values {
  return {
    Name,
    Provider: "openai",
    Status: {
      Mask: "********",
      LastAttempt: never,
      LastSuccess: never,
      Verified: true,
    },
    Block: { Reason: "throttled", Until },
  };
}

function quotaAndCooldown(name: string) {
  const row = within(screen.getByText(name).closest("tr")!);
  return row.getAllByRole("cell")[3].textContent ?? "";
}

test("two cooldown deadlines in the same minute stay distinguishable", async () => {
  // Start at a minute boundary far enough ahead that both deadlines are future.
  const minute = Math.floor(Date.now() / 60_000) * 60_000 + 120_000;
  const early = new Date(minute + 1000).toISOString();
  const late = new Date(minute + 59_000).toISOString();
  const rows = [throttled("early", early), throttled("late", late)];

  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "manage_keys"] },
    },
  };
  let listCalls = 0;
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "credential.list") {
      listCalls += 1;
      if (listCalls === 1) return Response.json({ resultJson: "[]" });
      if (listCalls === 2)
        return Response.json(
          { code: "internal", requestId: "refresh-failed-1" },
          { status: 500 },
        );
      return Response.json({ resultJson: JSON.stringify(rows) });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/provider-keys");
  render(<Console />);
  await screen.findByText("No records yet");

  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(listCalls).toBe(2));
  await screen.findByText("Stale data. Refresh to check for changes.");

  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(listCalls).toBe(3));
  await screen.findByRole("region", { name: "Provider keys table" });

  const earlyCell = quotaAndCooldown("early");
  const lateCell = quotaAndCooldown("late");
  expect(earlyCell).toMatch(/^Until /);
  expect(lateCell).toMatch(/^Until /);
  expect(earlyCell).not.toBe(lateCell);
  expect(earlyCell).toMatch(/:01\b/);
  expect(lateCell).toMatch(/:59\b/);
});
