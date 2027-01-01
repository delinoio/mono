// SPDX-License-Identifier: Apache-2.0
import { clone } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  type ListSandboxesResponse,
  SandboxSchema,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  type ListSnapshotsResponse,
  SnapshotSchema,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import { shortIdText } from "./components/ui.tsx";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const FIRST_ID = "01999aaa-bbbb-7ccc-8ddd-000000010000";
const SECOND_ID = "01999aaa-bbbb-7ccc-8ddd-000000020000";
const FIRST_SOURCE_ID = "01999bbb-bbbb-7ccc-8ddd-000000010000";
const SECOND_SOURCE_ID = "01999bbb-bbbb-7ccc-8ddd-000000020000";
const FIRST_SNAPSHOT_ID = "0193a002-1111-7000-8000-000000001111";
const SECOND_SNAPSHOT_ID = "0193a002-2222-7000-8000-000000002222";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** The mock API, except that ListSandboxes returns two running sandboxes with
 * the same shortened ID text. */
function collisionTransport(): Transport {
  const mock = createMockTransport({ userId: ADMIN });
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name !== "ListSandboxes") return response;
      const { sandboxes } = response.message as ListSandboxesResponse;
      const running = sandboxes.find(
        (sandbox) => sandbox.sandboxId === MOCK_IDS.runningSandbox,
      );
      if (running === undefined) return response;
      const first = clone(SandboxSchema, running);
      first.sandboxId = FIRST_ID;
      const second = clone(SandboxSchema, running);
      second.sandboxId = SECOND_ID;
      return {
        ...response,
        message: {
          ...response.message,
          sandboxes: [first, second],
        },
      } as typeof response;
    },
  };
}

/** The mock API, except that ListSnapshots returns two snapshots whose source
 * sandboxes have the same shortened ID text. */
function sourceSandboxCollisionTransport(): Transport {
  const mock = createMockTransport({ userId: ADMIN });
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name !== "ListSnapshots") return response;
      const { snapshots } = response.message as ListSnapshotsResponse;
      const seeded = snapshots[0];
      if (seeded === undefined) return response;
      const first = clone(SnapshotSchema, seeded);
      first.snapshotId = FIRST_SNAPSHOT_ID;
      first.sourceSandboxId = FIRST_SOURCE_ID;
      const second = clone(SnapshotSchema, seeded);
      second.snapshotId = SECOND_SNAPSHOT_ID;
      second.sourceSandboxId = SECOND_SOURCE_ID;
      return {
        ...response,
        message: {
          ...response.message,
          snapshots: [first, second],
        },
      } as typeof response;
    },
  };
}

describe("sandboxes that share a shortened ID", () => {
  test("the list links show and name distinct sandbox identifiers", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: collisionTransport(),
      userId: ADMIN,
    });

    expect(shortIdText(FIRST_ID)).toBe(shortIdText(SECOND_ID));
    const table = await screen.findByRole("table", {}, WAIT);
    const links = within(table).getAllByRole("link");
    expect(links).toHaveLength(2);

    const visibleNames = links.map((link) => link.textContent);
    expect(visibleNames).toEqual(expect.arrayContaining([FIRST_ID, SECOND_ID]));
    expect(new Set(visibleNames).size).toBe(2);
    expect(new Set(links.map((link) => link.getAttribute("href"))).size).toBe(
      2,
    );

    for (const id of [FIRST_ID, SECOND_ID]) {
      const link = within(table).getByRole("link", { name: id });
      expect(link.textContent).toBe(id);
      expect(link.getAttribute("href")).toContain(id);
    }
  });

  test("snapshot source sandbox links show and name distinct sandbox identifiers", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
      transport: sourceSandboxCollisionTransport(),
      userId: ADMIN,
    });

    expect(shortIdText(FIRST_SOURCE_ID)).toBe(shortIdText(SECOND_SOURCE_ID));
    const list = await screen.findByRole("list", { name: "Snapshots" }, WAIT);
    const links = within(list).getAllByRole("link");
    expect(links).toHaveLength(2);

    const visibleNames = links.map((link) => link.textContent);
    expect(visibleNames).toEqual(
      expect.arrayContaining([FIRST_SOURCE_ID, SECOND_SOURCE_ID]),
    );
    expect(new Set(visibleNames).size).toBe(2);
    expect(new Set(links.map((link) => link.getAttribute("href"))).size).toBe(
      2,
    );

    for (const id of [FIRST_SOURCE_ID, SECOND_SOURCE_ID]) {
      const link = within(list).getByRole("link", { name: id });
      expect(link.textContent).toBe(id);
      expect(link.getAttribute("href")).toContain(id);
    }
  });
});
