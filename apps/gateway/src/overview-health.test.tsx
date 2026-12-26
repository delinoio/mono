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

const updated = "2026-01-02T03:04:05Z";

function row(Model: string, Health: string, Updated = updated): Values {
  return { Provider: "openai", Model, Health, Updated };
}

// Opens Overview and returns the Workspace health badge for the status rows.
async function healthBadge(statuses: Values[], settled: RegExp) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view"] },
    },
    "status.get": statuses,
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
  return screen.findByText(settled, { selector: ".badge" });
}

test.each([
  ["a stale row", [row("gpt-5", "stale")], "1 stale · 0 healthy", "warning"],
  [
    "an unknown row",
    [row("gpt-5", "unknown", "0001-01-01T00:00:00Z")],
    "1 unknown · 0 healthy",
    null,
  ],
  [
    "healthy and stale rows",
    [row("gpt-5", "healthy"), row("gpt-4", "stale")],
    "1 stale · 1 healthy",
    "warning",
  ],
  [
    "healthy, stale, and unknown rows",
    [
      row("gpt-5", "healthy"),
      row("gpt-4", "stale"),
      row("gpt-3", "unknown", "0001-01-01T00:00:00Z"),
    ],
    "1 stale · 1 unknown · 1 healthy",
    "warning",
  ],
  [
    "a degraded row",
    [row("gpt-5", "healthy"), row("gpt-4", "degraded")],
    "1 degraded · 1 healthy",
    "warning",
  ],
  [
    "healthy rows",
    [row("gpt-5", "healthy")],
    "All 1 models healthy",
    "success",
  ],
])("summarizes %s", async (_, statuses, text, tone) => {
  const badge = await healthBadge(statuses, /healthy$/);
  expect(badge.textContent).toBe(text);
  expect(badge.className).toBe(tone ? `badge badge-${tone}` : "badge");
});

test("shows no probe data for an empty status list", async () => {
  const badge = await healthBadge([], /^No probe data yet$/);
  expect(badge.className).toBe("badge");
});
