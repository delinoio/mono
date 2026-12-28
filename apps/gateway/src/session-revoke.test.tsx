// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { formatDateTime } from "./format";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

// Signs in as the session "local" and opens My sessions with a second session.
// `session.list` keeps returning both, so only the console can drop a row.
async function openSessions(
  revoke: () => Response,
  sessions: Values[] = [{ ID: "local" }, { ID: "other" }],
) {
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
    "session.list": sessions,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "session.revoke") return revoke();
    return reply(results[action] ?? null);
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/access/sessions");
  render(<Console />);
  await screen.findByText("other");
}

function reply(result: unknown) {
  return Response.json({
    requestId: "request-1",
    resultJson: JSON.stringify(result),
  });
}

function listed(id: string) {
  return screen.queryByText(id, { selector: ".inset-row .cell-mono" });
}

function caption(id: string) {
  return listed(id)!.closest(".inset-row")!.querySelector(".caption")!
    .textContent;
}

// Presses Revoke on a row and submits the dialog that opens.
function revoke(id: string) {
  const row = listed(id)!.closest(".inset-row") as HTMLElement;
  fireEvent.click(within(row).getByRole("button", { name: "Revoke" }));
  const dialog = screen.getByRole("dialog");
  fireEvent.submit(
    within(dialog).getByLabelText("Session ID").closest("form")!,
  );
}

test("a revoked session leaves the active sessions list", async () => {
  await openSessions(() => reply(null));
  revoke("other");
  await within(screen.getByRole("dialog")).findByText(/^Request ID/);
  expect(listed("other")).toBeNull();
  expect(listed("local")).toBeTruthy();
});

test("a failed revoke keeps the session and shows the error", async () => {
  await openSessions(() =>
    Response.json({ code: "internal" }, { status: 500 }),
  );
  revoke("other");
  expect(
    await within(screen.getByRole("dialog")).findByRole("alert"),
  ).toBeTruthy();
  expect(listed("other")).toBeTruthy();
  expect(listed("local")).toBeTruthy();
});

test("revoking the current session returns to sign-in", async () => {
  await openSessions(() => reply(null));
  revoke("local");
  expect(await screen.findByLabelText("Email address")).toBeTruthy();
});

test("each listed session shows its own expiry", async () => {
  const local = "2026-03-04T17:30:00Z";
  const other = "2026-03-04T18:30:00Z";
  await openSessions(
    () => reply(null),
    [
      { Actor: "owner", ID: "local", Workspace: "", Expires: local },
      { Actor: "owner", ID: "other", Workspace: "", Expires: other },
    ],
  );
  expect(formatDateTime(local)).not.toBe(formatDateTime(other));
  expect(caption("local")).toBe(`Expires ${formatDateTime(local)}`);
  expect(caption("other")).toBe(`Expires ${formatDateTime(other)}`);
  expect(screen.getAllByText("Current tab")).toHaveLength(1);
  expect(
    within(listed("local")!.parentElement!).getByText("Current tab"),
  ).toBeTruthy();
});

test("a listed session without an expiry states the session lifetime", async () => {
  await openSessions(() => reply(null));
  expect(caption("other")).toBe("Active 12-hour session");
});
