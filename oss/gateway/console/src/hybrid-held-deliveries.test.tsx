// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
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

// Signs in as the installation owner on the Hybrid tab of Access.
function openHybrid(status: Values) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      InstallationOwner: true,
      Users: [{ ID: "owner", Email: "owner@example.org" }],
      Organizations: [],
      Teams: [],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Services: [],
      Bindings: [],
      Permissions: { w: ["manage_keys", "manage", "view"] },
    },
    "hybrid.status": status,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/access/hybrid");
  render(<Console />);
}

function replayId() {
  return within(screen.getByRole("dialog")).getByLabelText<HTMLInputElement>(
    "Held event ID",
  ).value;
}

test("lists every held Hybrid delivery with its own retry control", async () => {
  openHybrid({ Held: 2, HeldIDs: ["evt-a", "evt-b"], Pending: 1 });
  const row = (await screen.findByText("evt-a")).parentElement!;
  expect(screen.getByText("evt-b")).toBeTruthy();
  expect(
    screen.getAllByRole("button", { name: "Retry delivery" }),
  ).toHaveLength(2);
  // The scalar fields and the raw response stay.
  expect(screen.getByText("Pending")).toBeTruthy();
  expect(document.querySelector("details")?.textContent).toContain("HeldIDs");

  fireEvent.click(within(row).getByRole("button", { name: "Retry delivery" }));
  expect(replayId()).toBe("evt-a");
});

test("shows no held row when no delivery is held", async () => {
  // The Gateway sends a nil ID list as null.
  openHybrid({ Held: 0, HeldIDs: null, Pending: 0 });
  await screen.findByText("Pending");
  expect(screen.queryByRole("button", { name: "Retry delivery" })).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Retry delivery by ID" }));
  expect(replayId()).toBe("");
});
