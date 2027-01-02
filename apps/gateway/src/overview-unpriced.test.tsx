// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { setHost, Workspace } from "./embed";
import type { Values } from "./operations";

const directory = {
  Actor: "alice",
  Users: [{ ID: "alice" }],
  Organizations: [{ ID: "org-1", Name: "Default" }],
  Teams: [{ ID: "team-1", Name: "Default" }],
  Workspaces: [{ ID: "w", Name: "Default" }],
  Permissions: {
    w: ["view", "use", "manage"],
    "org-1": ["view", "manage"],
    "team-1": ["view", "manage"],
  },
};

let results: Values;

beforeEach(() => {
  results = {
    "identity.list": directory,
    "usage.get": { Requests: 3, Tokens: 400, MicroUSD: 0, Unpriced: 3 },
  };
  setHost({
    origin: "https://api.example",
    token: async () => "access-token",
    actions: new Set(["identity.list", "usage.get"]),
    accountUrl: "https://accounts.example",
    installations: () => <h1 id="title">Managed installations</h1>,
  });
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, init) => {
    const { action } = JSON.parse(String(init?.body));
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
});

afterEach(() => {
  cleanup();
  setHost(undefined);
  window.history.replaceState(null, "", window.location.pathname);
  rs.restoreAllMocks();
});

function spendCard() {
  const label = screen.getByText("Spend in USD", { selector: ".kpi-label" });
  const card = label.closest("article")!;
  return {
    value: card.querySelector(".value")?.textContent,
    caption: card.querySelector(".kpi-caption")?.textContent,
  };
}

function openOverview() {
  window.history.replaceState(null, "", window.location.pathname);
  render(
    <Workspace
      session={{ ID: "alice" }}
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );
}

test("Overview marks an unpriced spend total partial and keeps confirmed free zero spend unmarked", async () => {
  openOverview();
  await waitFor(() =>
    expect(spendCard()).toEqual({
      value: "$0.00 (partial)",
      caption: "Tracked usage · 3 unpriced requests",
    }),
  );

  results["usage.get"] = {
    Requests: 3,
    Tokens: 400,
    MicroUSD: 0,
    FreeRequests: 3,
  };
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(spendCard()).toEqual({
      value: "$0.00",
      caption: "Tracked usage",
    }),
  );
});

test("Overview marks a partly unpriced spend total partial and shows its known subtotal", async () => {
  results["usage.get"] = {
    Requests: 2,
    Tokens: 300,
    MicroUSD: 250_000,
    Unpriced: 1,
  };
  openOverview();
  await waitFor(() =>
    expect(spendCard()).toEqual({
      value: "$0.25 (partial)",
      caption: "Tracked usage · 1 unpriced request",
    }),
  );

  results["usage.get"] = {
    Requests: 2,
    Tokens: 300,
    MicroUSD: 250_000,
    Unpriced: 0,
  };
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(spendCard()).toEqual({
      value: "$0.25",
      caption: "Tracked usage",
    }),
  );
});
