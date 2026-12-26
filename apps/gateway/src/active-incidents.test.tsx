// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

// Signs in as an owner and opens the Service health tab with the given rows.
function openHealth(rows: Values[]) {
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
      Permissions: { w: ["manage", "view"] },
    },
    "status.get": rows,
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/health");
  return render(<Console />);
}

function service(model: string, health: string, recovered: string | null) {
  return {
    Provider: "openai",
    Model: model,
    Health: health,
    Updated: "2026-12-21T09:30:00Z",
    Failures: recovered ? 0 : 3,
    Incidents: [
      {
        Started: "2026-12-21T09:00:00Z",
        Recovered: recovered,
        Impact: "Requests failed",
      },
    ],
    Availability: {},
  };
}

// Returns the value and caption of the Active incidents tile.
async function activeIncidentsTile() {
  const label = await screen.findByText("Active incidents");
  const tile = label.closest("article");
  return [
    tile?.querySelector(".value")?.textContent,
    tile?.querySelector(".kpi-caption")?.textContent,
  ];
}

test("a stale service with an open incident is named instead of All clear", async () => {
  openHealth([service("gpt-stale", "stale", null)]);
  expect(await activeIncidentsTile()).toEqual(["1", "openai / gpt-stale"]);
  expect(await screen.findByText(/Ongoing incident since/)).toBeTruthy();
});

test("a degraded service is named before a stale one", async () => {
  openHealth([
    service("gpt-stale", "stale", null),
    service("gpt-degraded", "degraded", null),
  ]);
  expect(await activeIncidentsTile()).toEqual(["2", "openai / gpt-degraded"]);
});

test("the caption is All clear when no incident is open", async () => {
  openHealth([
    service("gpt-healthy", "healthy", "2026-12-21T09:10:00Z"),
    service("gpt-idle", "stale", "2026-12-21T09:10:00Z"),
  ]);
  expect(await activeIncidentsTile()).toEqual(["0", "All clear"]);
});
