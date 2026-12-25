// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { anyDashHref } from "../tools.ts";
import {
  connection,
  FakeBackend,
  fresh,
  stale,
} from "../testing/fake-backend.ts";
import { go, renderApp } from "../testing/render.tsx";
import { Access, ServiceId, SignInMethod } from "../types.ts";
import type { Issue } from "./issues.tsx";

const issue = (id: string, fields: Partial<Issue> = {}): Issue => ({
  id,
  name: `WEB-${id}`,
  title: `Problem ${id}`,
  culprit: null,
  level: "error",
  status: "unresolved",
  project: { id: "7", slug: "web", name: "Storefront" },
  eventCount: 3,
  userCount: 1,
  firstSeen: "2026-01-01T00:00:00Z",
  lastSeen: "2026-01-02T00:00:00Z",
  webUrl: "https://sentry.test/1",
  ...fields,
});

const organizations = (...slugs: string[]) =>
  fresh({
    organizations: slugs.map((slug) => ({ slug, name: slug.toUpperCase() })),
    nextCursor: null,
  });

function backendWith(issues: Issue[], fields = {}) {
  const sentry = connection(ServiceId.Sentry, "Shop", fields);
  const backend = new FakeBackend([sentry], {
    issue_organizations_list: () => organizations("acme"),
    issues_list: () => fresh({ issues, nextCursor: null }),
    issue_read: ({ issueId }) =>
      fresh(issues.find(({ id }) => id === issueId) ?? null),
    issue_latest_event_read: () =>
      fresh({
        id: "e",
        title: "",
        message: null,
        platform: null,
        receivedAt: null,
        exceptions: [
          {
            type: "TypeError",
            value: "no value",
            frames: [
              { file: "lib.js", function: "f", line: 1, inApp: false },
              { file: "old.ts", function: "a", line: 2, inApp: true },
              { file: "new.ts", function: "b", line: 1234, inApp: true },
            ],
          },
        ],
      }),
  });
  return { sentry, backend };
}

test("the home screen lists the problems of all connections, newest first", async () => {
  const { sentry, backend } = backendWith([
    issue("1", { lastSeen: "2026-01-02T00:00:00Z" }),
    issue("2", { lastSeen: "2026-01-03T00:00:00Z" }),
  ]);
  renderApp(backend, anyDashHref());
  const list = await screen.findByRole("list", { name: "Needs attention" });
  const links = await within(list).findAllByRole("link");
  expect(links.map((link) => link.getAttribute("href"))).toEqual([
    anyDashHref("c", sentry.id, "unresolved", "acme", "2"),
    anyDashHref("c", sentry.id, "unresolved", "acme", "1"),
  ]);
  expect(links[0]?.textContent).toContain("Shop, 3 events");
});

test("one failed organization does not hide the problems of another", async () => {
  const { backend } = backendWith([]);
  backend
    .on("issue_organizations_list", () => organizations("acme", "labs"))
    .on("issues_list", ({ organization }) =>
      organization === "acme"
        ? stale(null, "permission-denied")
        : fresh({ issues: [issue("5")], nextCursor: null }),
    );
  renderApp(backend, anyDashHref());
  expect(await screen.findByText("Problem 5")).toBeTruthy();
});

test("old data stays visible with the failure and its time", async () => {
  const { sentry, backend } = backendWith([]);
  backend.on("issues_list", () =>
    stale({ issues: [issue("1")], nextCursor: null }, "service-failed"),
  );
  renderApp(backend, anyDashHref("c", sentry.id));
  expect(await screen.findByText("Problem 1")).toBeTruthy();
  const alert = await screen.findByText(/Sentry has a problem/);
  expect(alert.textContent).toMatch(/Data from/);
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
});

test("the next page uses the cursor of the service", async () => {
  const { sentry, backend } = backendWith([]);
  backend.on("issues_list", ({ cursor }) =>
    fresh({
      issues: [issue(cursor === "p2" ? "2" : "1")],
      nextCursor: cursor === "p2" ? null : "p2",
    }),
  );
  renderApp(backend, anyDashHref("c", sentry.id));
  fireEvent.click(await screen.findByRole("button", { name: "Show more" }));
  expect(await screen.findByText("Problem 2")).toBeTruthy();
  expect(screen.getByText("Problem 1")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
});

test("an issue shows its own frames, the newest one first", async () => {
  const { sentry, backend } = backendWith([issue("1")]);
  renderApp(backend, anyDashHref("c", sentry.id, "unresolved", "acme", "1"));
  const code = await screen.findByText(/new\.ts/);
  expect(code.textContent).toBe("new.ts:1234  b\nold.ts:2  a");
  expect(screen.getByText("1 more stack frame is not shown.")).toBeTruthy();
});

test("resolving names the issue, and a failure keeps the dialog", async () => {
  const { sentry, backend } = backendWith([issue("1")]);
  let fails = true;
  backend.on("issue_resolve", () => {
    if (fails) throw { code: "timed-out" };
    return issue("1", { status: "resolved" });
  });
  renderApp(backend, anyDashHref("c", sentry.id, "unresolved", "acme", "1"));
  fireEvent.click(await screen.findByRole("button", { name: "Resolve" }));
  const dialog = await screen.findByRole("alertdialog", {
    name: "Resolve WEB-1?",
  });
  expect(within(dialog).getByText("Problem 1")).toBeTruthy();
  const confirm = within(dialog).getByRole("button", { name: "Resolve" });
  fireEvent.click(confirm);
  expect(
    await within(dialog).findByText(/The change may have been made/),
  ).toBeTruthy();

  fails = false;
  fireEvent.click(confirm);
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(backend.argsOf("issue_resolve")[1]).toEqual({
    connectionId: sentry.id,
    organization: "acme",
    issueId: "1",
    issueName: "WEB-1",
  });
  // The screen reads the issue again after the change.
  await waitFor(() =>
    expect(backend.argsOf("issue_read").length).toBeGreaterThan(1),
  );
});

test("read access offers a new sign-in instead of a change", async () => {
  const { sentry, backend } = backendWith([issue("1")], {
    signInMethod: SignInMethod.DeviceAuthorization,
    access: Access.Read,
    notificationAccess: true,
  });
  backend.on("sign_in_start", () => ({
    id: "s",
    method: "device-authorization",
    userCode: "CODE",
    expiresAtMs: 0,
  }));
  renderApp(backend, anyDashHref("c", sentry.id, "unresolved", "acme", "1"));
  const resolve = await screen.findByRole("button", { name: "Resolve" });
  expect(resolve.hasAttribute("disabled")).toBe(true);
  fireEvent.click(screen.getByRole("button", { name: "Allow changes" }));
  expect(await screen.findByText("CODE")).toBeTruthy();
  // The new sign-in replaces the old one, so it repeats the other access.
  expect(backend.argsOf("sign_in_start")).toEqual([
    {
      input: {
        connectionId: sentry.id,
        access: "read-write",
        notifications: true,
      },
    },
  ]);
});

test("a rejected token leads to the form for a new one", async () => {
  const { sentry, backend } = backendWith([]);
  backend.on("issue_organizations_list", () =>
    stale(null, "credential-expired"),
  );
  renderApp(backend, anyDashHref("c", sentry.id));
  const fix = await screen.findByRole("link", { name: "Fix the access" });
  expect(fix.getAttribute("href")).toBe(anyDashHref("c", sentry.id, "edit"));
});

test("a link to a page opens in the browser of the system", async () => {
  const { sentry, backend } = backendWith([issue("1")]);
  renderApp(backend, anyDashHref("c", sentry.id, "unresolved", "acme", "1"));
  fireEvent.click(
    await screen.findByRole("button", { name: "Open in the browser" }),
  );
  expect(backend.argsOf("link_open")).toEqual([
    { url: "https://sentry.test/1" },
  ]);
});

test("the way back to a list gives the focus to the item", async () => {
  const { sentry, backend } = backendWith([issue("1"), issue("2")]);
  const list = anyDashHref("c", sentry.id, "unresolved");
  const item = anyDashHref("c", sentry.id, "unresolved", "acme", "2");
  renderApp(backend, list);
  await screen.findByText("Problem 2");
  await go(item);
  await screen.findByRole("heading", { name: "Problem 2" });
  await go(list);
  expect(document.activeElement?.getAttribute("href")).toBe(item);
});

test("an issue without a project and numbers stays readable", async () => {
  const { sentry, backend } = backendWith([
    issue("1", { project: null, eventCount: null, userCount: null }),
  ]);
  renderApp(backend, anyDashHref("c", sentry.id, "unresolved", "acme", "1"));
  fireEvent.click(await screen.findByRole("button", { name: "Resolve" }));
  const dialog = await screen.findByRole("alertdialog");
  expect(dialog.textContent).toContain("the issue in Sentry");
  expect(screen.queryByText(/0 events/)).toBeNull();
});

test("the list keeps the organization of an opened issue", async () => {
  const { sentry, backend } = backendWith([issue("1")]);
  backend.on("issue_organizations_list", () => organizations("acme", "labs"));
  renderApp(backend, anyDashHref("c", sentry.id, "unresolved", "labs", "1"));
  const resolved = await screen.findByRole("radio", { name: "Resolved" });
  // A narrow window goes back to the list, and a wide one shows the list and
  // goes back to AnyDash.
  expect(
    screen
      .getAllByRole("link", { name: "Back" })
      .map((link) => link.getAttribute("href")),
  ).toEqual([anyDashHref("c", sentry.id, "unresolved", "labs"), anyDashHref()]);
  fireEvent.click(resolved);
  await waitFor(() =>
    expect(window.location.hash).toBe(
      anyDashHref("c", sentry.id, "resolved", "labs"),
    ),
  );
});

test("the last organization comes back from a later page", async () => {
  const { sentry, backend } = backendWith([]);
  window.localStorage.setItem(`delidev.choice.${sentry.id}.organization`, "b");
  backend
    .on("issue_organizations_list", ({ cursor }) =>
      fresh({
        organizations: [
          cursor ? { slug: "b", name: "B" } : { slug: "a", name: "A" },
        ],
        nextCursor: cursor ? null : "p2",
      }),
    )
    .on("issues_list", ({ organization }) =>
      fresh({ issues: [issue(`${organization}1`)], nextCursor: null }),
    );
  renderApp(backend, anyDashHref("c", sentry.id));
  const content = within(await screen.findByRole("main"));
  expect(await content.findByText("Problem b1")).toBeTruthy();
  expect(content.queryByText("Problem a1")).toBeNull();
});
