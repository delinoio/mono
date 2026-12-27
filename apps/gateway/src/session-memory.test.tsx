// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, restoreSession, type Values } from "./operations";

const storage = Object.getOwnPropertyDescriptor(window, "sessionStorage");

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  if (storage) Object.defineProperty(window, "sessionStorage", storage);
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
  Permissions: { w: ["manage", "view", "use"] },
};

// Answers every action and records the session that each request carries.
function mockGateway(session: Values = { ID: "local" }) {
  const calls: { action: string; header: string | null }[] = [];
  const results: Values = {
    login: session,
    "identity.list": directory,
    "usage.get": { Requests: 3, Tokens: 12, MicroUSD: 812500 },
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    const headers = new Headers(options?.headers);
    calls.push({ action, header: headers.get("X-Delino-Gateway-Console") });
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  return calls;
}

function blockStorage() {
  Object.defineProperty(window, "sessionStorage", {
    configurable: true,
    get() {
      throw new DOMException("blocked", "SecurityError");
    },
  });
}

async function signIn() {
  fireEvent.click(screen.getByRole("button", { name: "Password" }));
  fireEvent.change(screen.getByLabelText("Email address"), {
    target: { value: "owner@example.org" },
  });
  fireEvent.change(screen.getByLabelText("Password"), {
    target: { value: "example password" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
  await screen.findByText("$0.8125");
}

const leave = () => fireEvent(window, new Event("pagehide"));
const restore = () =>
  fireEvent(window, Object.assign(new Event("pageshow"), { persisted: true }));

test("a local session survives history restoration when tab storage throws", async () => {
  blockStorage();
  const calls = mockGateway();
  render(<Console />);
  await signIn();
  leave();
  expect(screen.queryByText("$0.8125")).toBeNull();
  const before = calls.length;
  restore();
  await screen.findByText("$0.8125");
  expect(screen.queryByLabelText("Email address")).toBeNull();
  expect(calls[before].action).toBe("identity.list");
  expect(calls.slice(before).every((call) => call.header === "local")).toBe(
    true,
  );
});

test("sign-out after a restoration leaves no ID to restore", async () => {
  blockStorage();
  const calls = mockGateway();
  render(<Console />);
  await signIn();
  leave();
  restore();
  await screen.findByText("$0.8125");
  fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
  await screen.findByLabelText("Email address");
  leave();
  const before = calls.length;
  restore();
  await screen.findByLabelText("Email address");
  expect(calls.slice(before)).toEqual([]);
});

test("a bearer session does not survive history restoration", async () => {
  blockStorage();
  mockGateway({ ID: "bearer", Token: "secret" });
  render(<Console />);
  await signIn();
  leave();
  restore();
  await screen.findByLabelText("Email address");
});

test("working tab storage still restores the session from the stored ID", async () => {
  const calls = mockGateway();
  render(<Console />);
  await signIn();
  expect(restoreSession(window)).toEqual({ ID: "local" });
  leave();
  expect(restoreSession(window)).toEqual({ ID: "local" });
  const before = calls.length;
  restore();
  await screen.findByText("$0.8125");
  expect(calls[before].action).toBe("identity.list");
  rememberSession(window, null);
});
