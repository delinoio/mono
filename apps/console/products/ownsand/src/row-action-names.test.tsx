// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import {
  ApiKeyState,
  EnrollmentTokenState,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { shortIdText } from "./components/ui.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { holdingTransport, renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

const namesOf = (scope: HTMLElement, role = "button") =>
  within(scope)
    .getAllByRole(role)
    .map((b) => b.getAttribute("aria-label") ?? b.textContent);

async function press(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

describe("snapshot and template rows", () => {
  async function twoSnapshots() {
    const { transport, seen } = holdingTransport([]);
    const snapshots = createClient(SnapshotService, transport);
    const second = (
      await snapshots.createSnapshot({
        organizationId: MOCK_IDS.acme,
        sandboxId: MOCK_IDS.runningSandbox,
      })
    ).snapshot!;
    await snapshots.createTemplate({
      organizationId: MOCK_IDS.acme,
      snapshotId: second.snapshotId,
      name: "row-action-template",
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport });
    await screen.findByRole("list", { name: "Snapshots" });
    await settle(60);
    return { secondId: second.snapshotId, seen };
  }

  test("every row button names its row and starts with its visible text", async () => {
    const { secondId } = await twoSnapshots();
    const firstShort = shortIdText(MOCK_IDS.snapshot);
    const secondShort = shortIdText(secondId);
    const snapshots = within(screen.getByRole("list", { name: "Snapshots" }));
    for (const shortId of [firstShort, secondShort]) {
      const row = within(snapshots.getByText(shortId).closest("li")!);
      expect(
        row.getByRole("button", { name: `Export snapshot ${shortId}` }),
      ).toBeTruthy();
      expect(
        row.getByRole("button", {
          name: `Make template from snapshot ${shortId}`,
        }),
      ).toBeTruthy();
      expect(
        row.getByRole("button", { name: `Delete snapshot ${shortId}` }),
      ).toBeTruthy();
    }
    await act(async () => {
      fireEvent.click(screen.getByRole("radio", { name: /^Templates \(/ }));
    });
    const templates = namesOf(
      await screen.findByRole("list", { name: "Templates" }),
    );
    expect(templates).toEqual([
      `Delete template node-24-toolchain from snapshot ${firstShort}`,
      `Delete template row-action-template from snapshot ${secondShort}`,
    ]);
    // The accessible name starts with the visible text, and the visible text
    // is unchanged.
    for (const button of screen.getAllByRole("button")) {
      const label = button.getAttribute("aria-label");
      if (label !== null) {
        expect(label.startsWith(button.textContent!.trim())).toBe(true);
      }
    }
    await act(async () => {
      fireEvent.click(screen.getByRole("radio", { name: /^Snapshots \(/ }));
    });
    expect(
      within(await screen.findByRole("list", { name: "Snapshots" }))
        .getAllByRole("button")
        .map((b) => b.textContent)
        .filter((t) => t === "Delete"),
    ).toHaveLength(2);
  });

  test("the snapshot delete confirmation names the snapshot, Cancel deletes nothing and confirm deletes only that snapshot", async () => {
    const { secondId, seen } = await twoSnapshots();
    const secondShort = shortIdText(secondId);
    await press(
      screen.getByRole("button", { name: `Delete snapshot ${secondShort}` }),
    );
    let dialog = await screen.findByRole("alertdialog", {
      name: `Delete the snapshot ${secondShort}?`,
    });
    expect(seen.DeleteSnapshot ?? 0).toBe(0);
    await press(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(
      screen.getByRole("button", { name: `Delete snapshot ${secondShort}` }),
    ).toBeTruthy();
    expect(seen.DeleteSnapshot ?? 0).toBe(0);

    // A snapshot with a template cannot be deleted; delete that template
    // first, then the snapshot.
    await act(async () => {
      fireEvent.click(screen.getByRole("radio", { name: /^Templates \(/ }));
    });
    await press(
      await screen.findByRole("button", {
        name: `Delete template row-action-template from snapshot ${secondShort}`,
      }),
    );
    dialog = await screen.findByRole("alertdialog");
    await press(
      within(dialog).getByRole("button", { name: "Delete template" }),
    );
    await act(async () => {
      fireEvent.click(screen.getByRole("radio", { name: /^Snapshots \(/ }));
    });
    await press(
      await screen.findByRole("button", {
        name: `Delete snapshot ${secondShort}`,
      }),
    );
    dialog = await screen.findByRole("alertdialog", {
      name: `Delete the snapshot ${secondShort}?`,
    });
    await press(
      within(dialog).getByRole("button", { name: "Delete snapshot" }),
    );
    expect(seen.DeleteSnapshot).toBe(1);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(
      screen.queryByRole("button", { name: `Delete snapshot ${secondShort}` }),
    ).toBeNull();
    expect(
      screen.getByRole("button", {
        name: `Delete snapshot ${shortIdText(MOCK_IDS.snapshot)}`,
      }),
    ).toBeTruthy();
  });
});

describe("enrollment token, API key and member rows", () => {
  test("enrollment token Revoke names the token prefix", async () => {
    // Fixed distinct prefixes: the mock's random token secrets would collide
    // with probability 1/65536 and then add the token ID to the labels.
    const tokens = [
      {
        enrollmentTokenId: "01900000-0000-7000-8000-000000000011",
        tokenPrefix: "ose_12ab",
      },
      {
        enrollmentTokenId: "01900000-0000-7000-8000-000000000012",
        tokenPrefix: "ose_34cd",
      },
    ];
    const nowSeconds = BigInt(Math.floor(Date.now() / 1_000));
    const listEnrollmentTokens = DeviceService.method.listEnrollmentTokens;
    const fixture = createRouterTransport((router) =>
      router.rpc(listEnrollmentTokens, () => ({
        tokens: tokens.map((token) => ({
          ...token,
          organizationId: MOCK_IDS.acme,
          state: EnrollmentTokenState.PENDING,
          createTime: { seconds: nowSeconds - 3_600n },
          expireTime: { seconds: nowSeconds + 3_600n },
        })),
      })),
    );
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        return (
          method.name === listEnrollmentTokens.name ? fixture : mock
        ).unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
    const list = await screen.findByRole("list", {
      name: "Enrollment tokens",
    });
    await settle(60);
    expect(namesOf(list)).toEqual([
      "Revoke enrollment token ose_12ab",
      "Revoke enrollment token ose_34cd",
    ]);
  });

  test("API key Revoke names the key and its prefix, also for equal names", async () => {
    const keys = [
      {
        apiKeyId: "01900000-0000-7000-8000-000000000001",
        keyPrefix: "osk_12ab",
      },
      {
        apiKeyId: "01900000-0000-7000-8000-000000000002",
        keyPrefix: "osk_34cd",
      },
    ];
    const listApiKeys = ApiKeyService.method.listApiKeys;
    const fixture = createRouterTransport((router) =>
      router.rpc(listApiKeys, () => ({
        apiKeys: keys.map((key) => ({
          ...key,
          organizationId: MOCK_IDS.acme,
          name: "ci-key",
          state: ApiKeyState.ACTIVE,
        })),
      })),
    );
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        return (method.name === listApiKeys.name ? fixture : mock).unary(
          method,
          ...args,
        );
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    const list = await screen.findByRole("list", { name: "API keys" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(2);
    for (const { keyPrefix } of keys) {
      const row = within(list).getByText(`${keyPrefix}…`).closest("li")!;
      expect(
        within(row).getByRole("button", {
          name: `Revoke API key ci-key (${keyPrefix})`,
        }),
      ).toBeTruthy();
    }
  });

  test("Remove names the member, and Revoke names the invitation", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/members`);
    const members = await screen.findByRole("list", { name: "Members" });
    await settle(60);
    expect(namesOf(members).filter((n) => n!.startsWith("Remove"))).toEqual([
      "Remove Jun Park",
      "Remove user-member-ada",
    ]);
    const invitations = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    expect(namesOf(invitations)).toEqual(["Revoke Member invitation osi_7f3a"]);
    // The visible text of every row button is unchanged.
    expect(within(invitations).getByRole("button").textContent).toBe("Revoke");
  });
});

describe("localized row action names", () => {
  // Each accessible name is the visible action text first, then the row it
  // acts on. Both the ordinary and the duplicate-name (ID) variants apply.
  const namedKeys = [
    ["members.remove", ["members.removeNamed"]],
    [
      "invitations.revoke",
      ["invitations.revokeNamed", "invitations.revokeNamedWithId"],
    ],
    ["apiKeys.revoke", ["apiKeys.revokeNamed", "apiKeys.revokeNamedWithId"]],
    [
      "enrollmentTokens.revoke",
      ["enrollmentTokens.revokeNamed", "enrollmentTokens.revokeNamedWithId"],
    ],
    ["snapshots.export", ["snapshots.exportNamed"]],
    ["snapshots.makeTemplate", ["snapshots.makeTemplateNamed"]],
    [
      "common.delete",
      [
        "snapshots.deleteNamed",
        "templates.deleteNamed",
        "templates.deleteNamedWithId",
      ],
    ],
  ] as const;
  const placeholders = (text: string) =>
    (text.match(/\{[a-zA-Z]+\}/g) ?? []).sort();

  for (const [language, catalog] of [
    ["de", de],
    ["es", es],
    ["fr", fr],
    ["ja", ja],
    ["ko", ko],
    ["pt-BR", ptBR],
    ["zh-Hans", zhHans],
  ] as const) {
    test(`${language} accessible names start with the visible action text and keep their identifiers`, () => {
      const messages: Record<string, string> = catalog;
      const source: Record<string, string> = en;
      for (const [visibleKey, namedList] of namedKeys) {
        const visible = messages[visibleKey]!;
        for (const key of namedList) {
          const name = messages[key]!;
          expect(name.startsWith(visible)).toBe(true);
          expect(name.length).toBeGreaterThan(visible.length);
          expect(placeholders(name)).toEqual(placeholders(source[key]!));
        }
      }
    });
  }
});
