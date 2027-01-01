// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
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
import { rememberSession } from "./operations";

const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");

function splitSelectors(header: string): string[] {
  const out: string[] = [];
  let depth = 0;
  let current = "";
  for (const ch of header) {
    if (ch === "(") depth += 1;
    else if (ch === ")") depth -= 1;
    if (ch === "," && depth === 0) {
      out.push(current.replace(/\s+/g, " ").trim());
      current = "";
      continue;
    }
    current += ch;
  }
  if (current.trim()) out.push(current.replace(/\s+/g, " ").trim());
  return out;
}

function forcedColorsStyles(): string {
  const marker = "@media (forced-colors: active)";
  const start = css.indexOf(marker);
  expect(start).toBeGreaterThan(-1);
  const open = css.indexOf("{", start);
  let depth = 0;
  for (let index = open; index < css.length; index += 1) {
    if (css[index] === "{") depth += 1;
    else if (css[index] === "}") {
      depth -= 1;
      if (depth === 0) return css.slice(open + 1, index);
    }
  }
  throw new Error("unclosed forced-colors block");
}

function ruleDeclarations(source: string, selector: string): string {
  for (const match of source.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    if (splitSelectors(match[1]!).includes(selector)) return match[2]!;
  }
  throw new Error(`missing rule for ${selector}`);
}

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
  Organizations: [{ ID: "org-1", Name: "Acme Org" }],
  Teams: [{ ID: "team-1", Name: "Platform" }],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Services: [],
  Bindings: [{ User: "owner", Scope: "org-1", Role: "owner" }],
  Permissions: {
    w: ["manage_keys", "manage", "view", "use"],
    "org-1": ["view", "manage", "manage_roles"],
    "team-1": ["view", "manage", "manage_roles"],
  },
};

function mockGateway(responses: Record<string, unknown> = {}) {
  const results: Record<string, unknown> = {
    login: { ID: "local" },
    "identity.list": directory,
    "usage.get": { Requests: 0, Tokens: 0, MicroUSD: 0 },
    "provider.list": [],
    "credential.list": [],
    "alias.list": [],
    "key.list": [],
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
    ...responses,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    const result = await results[action];
    if (result instanceof Response) return result;
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
}

function cards() {
  return Array.from(
    document.querySelectorAll<HTMLElement>("article.entity-card"),
  );
}

test("active filter pills and segmented controls keep a visible forced-colors state", () => {
  const forced = forcedColorsStyles();
  for (const selector of [".filter-pill-active", ".seg-btn-active"]) {
    for (const candidate of [selector, `${selector}:hover:not(:disabled)`]) {
      const rule = ruleDeclarations(forced, candidate);
      expect(rule, candidate).toContain("forced-color-adjust: none;");
      expect(rule, candidate).toContain("background: Highlight;");
      expect(rule, candidate).toContain("color: HighlightText;");
      expect(rule, candidate).toContain("box-shadow: none;");
    }
    expect(
      ruleDeclarations(forced, `${selector}:focus-visible`),
      `${selector}:focus-visible`,
    ).toContain("outline-color: CanvasText;");
  }
});

test("the Providers type filter marks only Mock as pressed", async () => {
  mockGateway({
    "provider.list": [
      { Name: "mock-one", Mock: true },
      { Name: "mock-two", Mock: true },
    ],
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.00");
  fireEvent.click(
    within(screen.getByRole("navigation")).getByText("Providers"),
  );
  await screen.findByRole("heading", { name: "Providers" });
  await waitFor(() => expect(cards()).toHaveLength(2));

  const group = screen.getByRole("group", { name: "Provider type" });
  const buttons = within(group).getAllByRole("button");
  expect(buttons.map((button) => button.textContent)).toEqual([
    "All",
    "Real",
    "Local",
    "Mock",
  ]);
  expect(buttons[0]!.getAttribute("aria-pressed")).toBe("true");

  fireEvent.click(within(group).getByRole("button", { name: "Mock" }));
  const search = screen.getByLabelText("Filter providers");
  search.focus();
  expect(document.activeElement).toBe(search);

  expect(cards()).toHaveLength(2);
  expect(
    buttons.map((button) => [
      button.textContent,
      button.className,
      button.getAttribute("aria-pressed"),
    ]),
  ).toEqual([
    ["All", "filter-pill", "false"],
    ["Real", "filter-pill", "false"],
    ["Local", "filter-pill", "false"],
    ["Mock", "filter-pill filter-pill-active", "true"],
  ]);
});
