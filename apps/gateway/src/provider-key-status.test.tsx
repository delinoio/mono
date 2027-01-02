// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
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
  rs.useRealTimers();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const never = "0001-01-01T00:00:00Z";
const attempted = "2026-01-02T00:00:00Z";
const later = new Date(Date.now() + 3_600_000).toISOString();

function key(Name: string, Verified: boolean, LastAttempt: string): Values {
  return {
    Name,
    Provider: "openai",
    Status: { Mask: "********", LastAttempt, LastSuccess: never, Verified },
    Block: null,
  };
}

async function openKeys(rows: Values[], useFakeTimerSetup = false) {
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
  if (useFakeTimerSetup) {
    await act(async () => {
      render(<Console />);
      for (let i = 0; i < 20; i++) await Promise.resolve();
    });
  } else {
    render(<Console />);
    await screen.findByRole("region", { name: "Provider keys table" });
  }
}

function status(name: string) {
  const cells = within(screen.getByText(name).closest("tr")!).getAllByRole(
    "cell",
  );
  return {
    text: cells[2].textContent,
    tone: cells[2].querySelector(".badge")!.className,
  };
}

function active() {
  return screen.getByText("Active credentials").closest("article")!.textContent;
}

test("a failed key shows Error and does not count as active", async () => {
  await openKeys([
    key("failed", false, attempted),
    key("verified", true, attempted),
    key("new", false, never),
    {
      ...key("cooling", false, attempted),
      Block: { Reason: "throttled", Until: later },
    },
  ]);
  expect(status("failed")).toEqual({
    text: "Error",
    tone: "badge badge-danger",
  });
  expect(status("verified").text).toBe("Active");
  expect(status("new")).toEqual({
    text: "Active",
    tone: "badge badge-success",
  });
  expect(status("cooling")).toEqual({
    text: "CooldownToo many requests",
    tone: "badge badge-warning",
  });
  expect(active()).toBe("Active credentials21 cooling down · 1 failed");
});

test("a cooldown shows its block reason until it ends", async () => {
  const blocked = (Reason: string, Until = later) => ({
    ...key(Reason, true, attempted),
    Block: { Reason, Until },
  });
  await openKeys([
    blocked("throttled"),
    blocked("unauthorized"),
    blocked("exhausted"),
    { ...key("no-block", true, attempted), CooldownUntil: later },
    { ...blocked("throttled", attempted), Name: "ended" },
  ]);
  expect(status("throttled").text).toBe("CooldownToo many requests");
  expect(status("unauthorized").text).toBe("CooldownRejected by the provider");
  expect(status("exhausted").text).toBe("CooldownQuota or balance used up");
  expect(status("no-block").text).toBe("Active");
  expect(status("ended").text).toBe("Active");
  expect(active()).toBe("Active credentials23 cooling down");
});

test("a cooldown expires in the row and active count without another interaction", async () => {
  const now = Date.parse("2026-12-30T00:00:00Z");
  rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
  await openKeys(
    [
      {
        ...key("cooling", true, attempted),
        Block: {
          Reason: "throttled",
          Until: new Date(now + 2000).toISOString(),
        },
      },
      key("already active", true, attempted),
    ],
    true,
  );

  expect(status("cooling").text).toBe("CooldownToo many requests");
  expect(active()).toBe("Active credentials11 cooling down");

  act(() => rs.advanceTimersByTime(1999));
  expect(status("cooling").text).toBe("CooldownToo many requests");
  act(() => rs.advanceTimersByTime(1));
  expect(status("cooling").text).toBe("Active");
  expect(active()).toBe("Active credentials2None in cooldown");
});

test("an expired cooldown completes the overview credential step without another interaction", async () => {
  const now = Date.parse("2026-12-30T00:00:00Z");
  rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "manage_keys"] },
    },
    "credential.list": [
      {
        ...key("cooling", true, attempted),
        Block: {
          Reason: "throttled",
          Until: new Date(now + 2000).toISOString(),
        },
      },
    ],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({ resultJson: JSON.stringify(results[action] ?? []) });
  });
  rememberSession(window, { ID: "local" });
  await act(async () => {
    render(<Console />);
    for (let i = 0; i < 20; i++) await Promise.resolve();
  });

  expect(
    screen.queryByRole("button", { name: /1 active credential/ }),
  ).toBeNull();
  act(() => rs.advanceTimersByTime(2000));
  expect(
    screen.getByRole("button", { name: /1 active credential/ }),
  ).toBeTruthy();
});

test("an account that needs its owner shows Reconnect needed", async () => {
  await openKeys([
    {
      ...key("rejected", true, attempted),
      AccountStatus: "reconnect_needed",
    },
    {
      ...key("blocked", true, attempted),
      AccountStatus: "reconnect_needed",
      Block: { Reason: "unauthorized", Until: later },
    },
    { ...key("unread", false, attempted), AccountStatus: "reconnect_needed" },
    { ...key("healthy", true, attempted), AccountStatus: "active" },
  ]);
  expect(status("rejected")).toEqual({
    text: "Reconnect needed",
    tone: "badge badge-danger",
  });
  // A cooldown and a failed attempt say more about the cause.
  expect(status("blocked").text).toBe("CooldownRejected by the provider");
  expect(status("unread").text).toBe("Error");
  expect(status("healthy").text).toBe("Active");
  expect(active()).toBe(
    "Active credentials11 cooling down · 1 failed · 1 needs to reconnect",
  );
});

test("a key manager can rotate shared keys and their own account", async () => {
  await openKeys([
    { ...key("mine", true, attempted), Owner: "owner" },
    { ...key("theirs", true, attempted), Owner: "bob" },
    key("shared", true, attempted),
  ]);
  const row = (name: string) => within(screen.getByText(name).closest("tr")!);
  const otherOwner = row("theirs");
  expect(
    otherOwner.queryByRole("button", { name: "Rotate theirs" }),
  ).toBeNull();
  expect(
    otherOwner.getByRole("button", { name: "Inspect theirs" }),
  ).toBeTruthy();
  expect(
    otherOwner.getByRole("button", { name: "Revoke theirs" }),
  ).toBeTruthy();

  for (const [name, count] of [
    ["mine", 1],
    ["shared", 0],
  ] as const) {
    fireEvent.click(row(name).getByRole("button", { name: `Rotate ${name}` }));
    expect(screen.queryAllByLabelText(/^This is my own account/)).toHaveLength(
      count,
    );
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  }
});

test("an exhausted counter shows 0 and a missing counter shows nothing", async () => {
  const quota = (Name: string, Quota: Values, extra: Values = {}) => ({
    ...key(Name, true, attempted),
    Quota,
    ...extra,
  });
  await openKeys([
    quota("tokens-out", { Requests: null, Tokens: 0 }),
    quota("both-out", {
      Requests: 0,
      Tokens: 0,
      RemainingRequests: 99,
      RemainingTokens: 99,
    }),
    quota("requests-only", { Requests: 5, Tokens: null }),
    quota("unprobed", { Requests: null, Tokens: null }),
    quota("few-tokens", { Requests: null, Tokens: 7 }),
    quota(
      "cooling",
      { Requests: null, Tokens: 0 },
      { Block: { Reason: "throttled", Until: later } },
    ),
  ]);
  const cell = (name: string) =>
    within(screen.getByText(name).closest("tr")!).getAllByRole("cell")[3]
      .textContent;
  expect(cell("tokens-out")).toBe("0 tok left");
  expect(cell("both-out")).toBe("0 req · 0 tok left");
  expect(cell("requests-only")).toBe("5 req left");
  expect(cell("unprobed")).toBe("Unknown (no recent report)");
  expect(cell("few-tokens")).toBe("7 tok left");
  expect(cell("cooling")).toMatch(/^Until /);
});

test("an expired quota counter disappears at its reset while the other remains", async () => {
  const now = Date.parse("2026-12-30T00:00:00Z");
  const observedAt = new Date(now - 60_000).toISOString();
  const early = new Date(now + 3000).toISOString();
  const late = new Date(now + 45_000).toISOString();
  const active = (Name: string, Quota: Values): Values => ({
    ...key(Name, true, attempted),
    Quota: { ...Quota, ObservedAt: observedAt },
  });
  let rows = [
    active("requests-out", {
      Requests: 0,
      Tokens: 230,
      RequestsReset: early,
      TokensReset: late,
    }),
    active("tokens-out", {
      Requests: 8,
      Tokens: 7,
      RequestsReset: late,
      TokensReset: early,
    }),
  ];
  let lists = 0;
  rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "credential.list") lists += 1;
    const result =
      action === "credential.list"
        ? rows
        : action === "identity.list"
          ? {
              Actor: "owner",
              Workspaces: [{ ID: "w", Name: "Workspace one" }],
              Permissions: { w: ["view", "manage_keys"] },
            }
          : null;
    return Response.json({ resultJson: JSON.stringify(result) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/provider-keys");
  await act(async () => {
    render(<Console />);
    for (let i = 0; i < 20; i++) await Promise.resolve();
  });
  const cell = (name: string) =>
    within(screen.getByText(name).closest("tr")!).getAllByRole("cell")[3]
      .textContent;
  expect(cell("requests-out")).toBe("0 req · 230 tok left");
  expect(cell("tokens-out")).toBe("8 req · 7 tok left");

  act(() => rs.advanceTimersByTime(3001));
  expect(cell("requests-out")).toBe("230 tok left");
  expect(cell("tokens-out")).toBe("8 req left");

  rows = [
    active("requests-out", {
      Requests: null,
      Tokens: 230,
      RequestsReset: early,
      TokensReset: late,
    }),
    active("tokens-out", {
      Requests: 8,
      Tokens: null,
      RequestsReset: late,
      TokensReset: early,
    }),
  ];
  const search = screen.getByRole("searchbox", {
    name: "Filter provider keys",
  });
  fireEvent.change(search, { target: { value: "out" } });
  fireEvent.change(search, { target: { value: "" } });
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    for (let i = 0; i < 20; i++) await Promise.resolve();
  });
  expect(lists).toBe(2);
  expect(cell("requests-out")).toBe("230 tok left");
  expect(cell("tokens-out")).toBe("8 req left");
});
