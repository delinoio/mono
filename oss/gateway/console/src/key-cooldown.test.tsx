// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const directory = {
  Actor: "owner",
  InstallationOwner: true,
  Users: [{ ID: "owner", Email: "owner@example.org" }],
  Organizations: [],
  Teams: [],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Services: [],
  Bindings: [],
  Permissions: { w: ["manage_keys", "manage", "view", "use"] },
};

async function openConfiguration(config: Values) {
  const results: Values = {
    "identity.list": directory,
    "usage.get": { Requests: 3, Tokens: 12, MicroUSD: 812500 },
    "provider.list": [],
    "credential.list": [],
    "alias.list": [],
    "key.list": [],
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
    "config.get": config,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(screen.getByRole("button", { name: "Configuration" }));
  await screen.findByText("Timeouts & Probes");
}

function row(label: string) {
  return screen.getByText(label).nextElementSibling?.textContent;
}

// config.get returns Health.KeyCooldown as integer nanoseconds.
test.each([
  [60_000_000_000, "60 s"],
  [90_000_000_000, "90 s"],
  [1_500_000_000, "1.5 s"],
  [3_600_000_000_000, "3600 s"],
])("the Key cooldown row shows %d ns as %s", async (nanoseconds, shown) => {
  await openConfiguration({
    DefaultAlias: "coding-primary",
    TimeoutSeconds: 60,
    Health: { Failures: 3, Recoveries: 1, KeyCooldown: nanoseconds },
  });
  expect(row("Key cooldown")).toBe(shown);
  expect(row("Health threshold")).toBe("3 fail / 1 recover");
  expect(row("Request / First / Idle")).toBe("60s / 0s / 0s");
  // The YAML card goes back to config.apply, so it keeps nanoseconds.
  expect(
    screen.getByRole("button", { name: "Preview changes" }).closest("article")
      ?.textContent,
  ).toContain(`KeyCooldown: ${nanoseconds}`);
});
