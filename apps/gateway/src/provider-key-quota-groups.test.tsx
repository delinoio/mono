// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const never = "0001-01-01T00:00:00Z";

function key(Name: string, Provider: string, extra: Values = {}): Values {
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
    ...extra,
  };
}

async function openKeys(rows: Values[]) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "manage_keys"] },
    },
    "credential.list": rows,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({ resultJson: JSON.stringify(results[action]) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/provider-keys");
  render(<Console />);
  await screen.findByRole("region", { name: "Provider keys table" });
}

test("Quota groups counts shared and owned pools by provider", async () => {
  const quotaGroup = "team";
  await openKeys([
    key("north-shared", "north", { QuotaGroup: quotaGroup }),
    key("north-owned", "north", { QuotaGroup: quotaGroup, Owner: "owner" }),
    key("south-shared", "south", { QuotaGroup: quotaGroup }),
    key("north-ungrouped", "north"),
    key("south-ungrouped", "south"),
  ]);

  const card = screen
    .getByText("Quota groups", { selector: ".kpi-label" })
    .closest("article")!;
  expect(card.querySelector(".value")?.textContent).toBe("3");
});
