// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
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

async function openKeys(rows: Values[]) {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    const results: Values = {
      "identity.list": {
        Actor: "owner",
        Workspaces: [{ ID: "w", Name: "Workspace one" }],
        Permissions: { w: ["view", "manage_keys"] },
      },
      "credential.list": rows,
    };
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/provider-keys");
  render(<Console />);
  await screen.findByRole("region", { name: "Provider keys table" });
}

// Layout is not computed in happy-dom, and horizontal scrolling can move the
// key name column out of view at narrow widths. Each row action must still
// name its provider key on its own.
test("each provider key row action names its key", async () => {
  await openKeys([key("daily", "north"), key("nightly", "south")]);
  const table = within(
    screen.getByRole("region", { name: "Provider keys table" }),
  );

  expect(
    table
      .getAllByRole("button")
      .map((action) => action.getAttribute("aria-label")),
  ).toEqual([
    "Rotate daily",
    "Inspect daily",
    "Revoke daily",
    "Rotate nightly",
    "Inspect nightly",
    "Revoke nightly",
  ]);
  expect(screen.queryByRole("button", { name: "Rotate" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Revoke" })).toBeNull();
});
