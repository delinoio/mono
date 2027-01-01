// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { EnrollmentTokenState } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { cleanup, screen, within } from "@testing-library/react";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import { shortIdText } from "./components/ui.tsx";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const USED_DEVICE_IDS = [
  "0194026a-0000-7000-8000-000000009999",
  "0194026a-1111-7000-8000-000000009999",
] as const;
const UNIQUE_DEVICE_ID = "0194026b-0000-7000-8000-000000001111";
const USED_TOKEN_IDS = [
  "0194993a-5800-7000-8000-000000000011",
  "0194993a-5800-7000-8000-000000000012",
  "0194993a-5800-7000-8000-000000000015",
] as const;
const PENDING_TOKEN_IDS = [
  "0194993a-5800-7000-8000-000000000013",
  "0194993a-5800-7000-8000-000000000014",
] as const;
const PENDING_PREFIX = "ose_12ab";
const CATALOGS = { en, de } as const;

function tokens(organizationId: string) {
  const createTime = { seconds: 1760000000n };
  // A pending token must be unexpired when the list returns it.
  const expireTime = { seconds: 4102444800n };
  const used = (
    enrollmentTokenId: string,
    deviceId: string,
    tokenPrefix: string,
  ) => ({
    organizationId,
    enrollmentTokenId,
    state: EnrollmentTokenState.USED,
    createTime,
    expireTime,
    useTime: createTime,
    deviceId,
    tokenPrefix,
  });
  const pending = (enrollmentTokenId: string) => ({
    organizationId,
    enrollmentTokenId,
    state: EnrollmentTokenState.PENDING,
    createTime,
    expireTime,
    tokenPrefix: PENDING_PREFIX,
  });
  return [
    used(USED_TOKEN_IDS[0], USED_DEVICE_IDS[0], "ose_11aa"),
    used(USED_TOKEN_IDS[1], USED_DEVICE_IDS[1], "ose_22bb"),
    used(USED_TOKEN_IDS[2], UNIQUE_DEVICE_ID, "ose_33cc"),
    pending(PENDING_TOKEN_IDS[0]),
    pending(PENDING_TOKEN_IDS[1]),
  ];
}

function collisionTransport(): Transport {
  const listEnrollmentTokens = DeviceService.method.listEnrollmentTokens;
  const fixture = createRouterTransport((router) =>
    router.rpc(listEnrollmentTokens, (request) => ({
      tokens: tokens(request.organizationId),
    })),
  );
  const mock = createMockTransport();
  return {
    ...mock,
    unary(method, ...args) {
      return (method.name === listEnrollmentTokens.name ? fixture : mock).unary(
        method,
        ...args,
      );
    },
  };
}

function text(
  catalog: Record<string, string>,
  key: string,
  values: Record<string, string>,
): string {
  return catalog[key]!.replace(/\{(\w+)\}/g, (_, name: string) => {
    const value = values[name];
    if (value === undefined) throw new Error(`missing value ${name}`);
    return value;
  });
}

describe("enrollment token device IDs", () => {
  beforeEach(() => {
    window.sessionStorage.clear();
    window.localStorage.clear();
  });

  afterEach(() => {
    cleanup();
  });

  for (const lang of ["en", "de"] as const) {
    test(`expands only colliding device abbreviations in ${lang}`, async () => {
      const catalog: Record<string, string> = CATALOGS[lang];
      const initial = await loadInitialLanguage([lang]);
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
        transport: collisionTransport(),
        wrap: (console) => (
          <I18nProvider initial={initial}>{console}</I18nProvider>
        ),
      });
      const list = await screen.findByRole("list", {
        name: catalog["enrollmentTokens.list"]!,
      });
      const rows = within(list).getAllByRole("listitem");
      expect(rows).toHaveLength(5);
      const rowWithText = (value: string) => {
        const row = rows.find((candidate) =>
          candidate.textContent?.includes(value),
        );
        expect(row).toBeTruthy();
        return row!;
      };

      for (const deviceId of USED_DEVICE_IDS) {
        const row = rowWithText(
          text(catalog, "enrollmentTokens.rowDevice", {
            device: deviceId,
          }),
        );
        expect(within(row).getByText(deviceId).tagName).toBe("CODE");
      }
      expect(
        within(list).queryByText(shortIdText(USED_DEVICE_IDS[0])),
      ).toBeNull();

      const uniqueRow = rowWithText(
        text(catalog, "enrollmentTokens.rowDevice", {
          device: shortIdText(UNIQUE_DEVICE_ID),
        }),
      );
      expect(
        within(uniqueRow).getByText(shortIdText(UNIQUE_DEVICE_ID)).tagName,
      ).toBe("CODE");
      expect(uniqueRow.textContent).not.toContain(UNIQUE_DEVICE_ID);

      for (const id of PENDING_TOKEN_IDS) {
        const row = rowWithText(text(catalog, "invitations.recordId", { id }));
        expect(within(row).getByText(id).tagName).toBe("CODE");
        expect(
          within(row).getByRole("button", {
            name: text(catalog, "enrollmentTokens.revokeNamedWithId", {
              prefix: PENDING_PREFIX,
              id,
            }),
          }),
        ).toBeTruthy();
      }
    });
  }
});
