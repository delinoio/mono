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

const now = Date.parse("2026-12-28T00:00:00Z");
const lifetime = 2650;
const deadline = new Date(now + lifetime).toISOString();

const directory = {
  Actor: "owner",
  InstallationOwner: true,
  Users: [{ ID: "owner" }],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Services: [],
  Permissions: { w: ["manage_keys", "manage", "view", "use"] },
};

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.useRealTimers();
  rs.restoreAllMocks();
});

function mockGateway(responses: Record<string, unknown> = {}) {
  const calls: { action: string; input: Values }[] = [];
  const results: Record<string, unknown> = {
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
    const { action, inputJson } = JSON.parse(String(options?.body));
    calls.push({ action, input: JSON.parse(inputJson) });
    const result = results[action];
    if (result instanceof Response) return result;
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  return calls;
}

function keyRow(fields: Values = {}) {
  return {
    ID: "key-1",
    Name: "ci-key",
    Owner: "owner",
    Versions: [{ ID: "v1" }],
    ...fields,
  };
}

async function flush() {
  await act(async () => {
    for (let i = 0; i < 50; i++) await Promise.resolve();
  });
}

async function openKeys(responses: Record<string, unknown>) {
  rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
  const calls = mockGateway(responses);
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/virtual-keys");
  render(<Console />);
  await flush();
  return calls;
}

test("an open rotate form stops offering key.rotate when its primary key expires", async () => {
  const calls = await openKeys({
    "key.list": [keyRow({ ExpiresAt: deadline })],
    "key.rotate": () => Response.json({ code: "internal" }, { status: 500 }),
  });

  fireEvent.click(
    screen.getByRole("button", { name: "Rotate ci-key (key-1)" }),
  );
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByRole("heading", { name: "Rotate key" })).toBeTruthy();
  expect(dialog.queryByRole("alert")).toBeNull();

  act(() => rs.advanceTimersByTime(lifetime));

  const alert = dialog.getByRole("alert");
  expect(alert.textContent).toContain("Expired");
  expect(alert.textContent).toContain("Rotate key is no longer available");
  const submit = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Rotate key",
  });
  expect(submit.disabled).toBe(true);

  fireEvent.click(submit);
  fireEvent.submit(submit.closest("form")!);
  await flush();
  expect(calls.filter((call) => call.action === "key.rotate")).toHaveLength(0);
});

test("an open edit form stops offering key.update when the last version is revoked", async () => {
  const calls = await openKeys({
    "key.list": [keyRow({ Versions: [{ ID: "v1", RevokedAt: deadline }] })],
    "key.update": () => Response.json({ code: "internal" }, { status: 500 }),
  });

  fireEvent.click(screen.getByRole("button", { name: "Edit ci-key (key-1)" }));
  const dialog = within(screen.getByRole("dialog"));
  expect(
    dialog.getByRole("heading", { name: "Change key limits" }),
  ).toBeTruthy();
  expect(dialog.queryByRole("alert")).toBeNull();

  act(() => rs.advanceTimersByTime(lifetime));

  const alert = dialog.getByRole("alert");
  expect(alert.textContent).toContain("Revoked");
  expect(alert.textContent).toContain(
    "Change key limits is no longer available",
  );
  const submit = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Change key limits",
  });
  expect(submit.disabled).toBe(true);

  fireEvent.click(submit);
  fireEvent.submit(submit.closest("form")!);
  await flush();
  expect(calls.filter((call) => call.action === "key.update")).toHaveLength(0);
});

test.each([
  {
    action: "key.rotate",
    label: "Rotate ci-key (key-1)",
    heading: "Rotate key",
  },
  {
    action: "key.update",
    label: "Edit ci-key (key-1)",
    heading: "Change key limits",
  },
])(
  "the row-scoped $heading form keeps the selected key ID and reports its expiry",
  async ({ action, label, heading }) => {
    const calls = await openKeys({
      "key.list": [
        keyRow({ ExpiresAt: deadline }),
        keyRow({ ID: "key-2", Name: "other-key" }),
      ],
      [action]: () => Response.json({ code: "internal" }, { status: 500 }),
    });

    fireEvent.click(screen.getByRole("button", { name: label }));
    const dialog = within(screen.getByRole("dialog"));
    expect(dialog.getByRole("heading", { name: heading })).toBeTruthy();
    const keyId = dialog.getByLabelText<HTMLInputElement>(/Virtual key ID/);
    expect(keyId.value).toBe("key-1");
    expect(keyId.readOnly).toBe(true);

    act(() => rs.advanceTimersByTime(lifetime));

    const alert = dialog.getByRole("alert");
    expect(alert.textContent).toContain("Expired");
    expect(alert.textContent).not.toContain("key-2");
    const submit = dialog.getByRole<HTMLButtonElement>("button", {
      name: heading,
    });
    expect(submit.disabled).toBe(true);
    fireEvent.submit(submit.closest("form")!);
    await flush();
    expect(calls.filter((call) => call.action === action)).toHaveLength(0);
  },
);
