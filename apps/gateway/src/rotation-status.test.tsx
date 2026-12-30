// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { cleanup, render, screen, within } from "@testing-library/react";
import { formatDateTime } from "./format";
import type { Values } from "./operations";
import { VirtualKeysPage } from "./pages/access-policy";
import type { PageContext } from "./pages/types";

afterEach(cleanup);

const early = "2027-01-02T03:04:00Z";
const late = "2027-02-03T04:05:00Z";

// Every row carries the `key.list` status strings that keys/rotation.go sends.
function key(name: string, status?: string, extra: Values = {}): Values {
  return {
    ID: name,
    Name: name,
    Versions: [{ ID: "v1" }],
    Rotation: status ? { Status: status, At: early } : null,
    ...extra,
  };
}

function renderKeys(rows: Values[]) {
  const context = { permissions: [], data: rows, open: () => {} };
  render(<VirtualKeysPage {...(context as unknown as PageContext)} />);
}

function row(name: string) {
  const inspect = screen.getByRole("button", {
    name: `Inspect ${name} (${name})`,
  });
  return within(inspect.closest("tr") as HTMLElement);
}

function rotationKpi() {
  const card = screen.getByText("Scheduled rotations").closest("article");
  return (card as HTMLElement).textContent;
}

function badge(at: string) {
  return `Scheduled · ${formatDateTime(at)}`;
}

test("an unconfirmed rotation is counted, badged and part of Next", () => {
  renderKeys([
    key("in-flight", "unconfirmed"),
    key("waiting", "scheduled", {
      Rotation: { Status: "scheduled", At: late },
    }),
    key("plain"),
  ]);

  expect(rotationKpi()).toBe(
    `Scheduled rotations2Next: ${formatDateTime(early)}`,
  );
  expect(row("in-flight").getByText(badge(early))).toBeTruthy();
  expect(row("waiting").getByText(badge(late))).toBeTruthy();
  expect(row("plain").queryByText(/^Scheduled ·/)).toBeNull();
});

test("a scheduled rotation alone is counted and part of Next", () => {
  renderKeys([
    key("waiting", "scheduled", {
      Rotation: { Status: "scheduled", At: late },
    }),
  ]);

  expect(rotationKpi()).toBe(
    `Scheduled rotations1Next: ${formatDateTime(late)}`,
  );
});

test("Next names the earliest instant across UTC offsets", () => {
  // The text order of these two times is the reverse of their time order.
  const earlier = "2027-01-02T09:00:00+09:00";
  const later = "2027-01-02T01:00:00Z";
  renderKeys(
    [later, earlier].map((At) =>
      key(At, "scheduled", { Rotation: { Status: "scheduled", At } }),
    ),
  );

  expect(rotationKpi()).toBe(
    `Scheduled rotations2Next: ${formatDateTime(earlier)}`,
  );
});

test("finished rotations and revoked keys do not show a pending rotation", () => {
  renderKeys([
    key("done", "delivered"),
    key("dropped", "cancelled"),
    key("gone", "unconfirmed", { RevokedAt: early }),
  ]);

  expect(row("done").queryByText(/^Scheduled ·/)).toBeNull();
  expect(row("dropped").queryByText(/^Scheduled ·/)).toBeNull();
  expect(row("gone").queryByText(/^Scheduled ·/)).toBeNull();
  expect(row("gone").getByText(/^Revoked \S/)).toBeTruthy();
});
