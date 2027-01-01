// SPDX-License-Identifier: Apache-2.0
// Both enrollment token filter counts follow the selected language's number
// format, including when the list spans several pages.
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import { EnrollmentTokenState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type EnrollmentToken,
  EnrollmentTokenSchema,
  type ListEnrollmentTokensRequest,
  ListEnrollmentTokensResponseSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const PAGE_COUNT = 5;
const PAGE_SIZE = 200;
const TOKEN_COUNT = PAGE_COUNT * PAGE_SIZE;
const WAIT = { timeout: 60_000 };
const TEST_TIMEOUT_MS = 120_000;

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** Pending enrollment tokens spread over five full pages of 200 rows. */
function pendingPages(): EnrollmentToken[][] {
  const nowSeconds = BigInt(Math.floor(Date.now() / 1_000));
  const tokens = Array.from({ length: TOKEN_COUNT }, (_, index) =>
    create(EnrollmentTokenSchema, {
      enrollmentTokenId: `018f0000-0000-7000-8000-${String(index + 1).padStart(12, "0")}`,
      organizationId: MOCK_IDS.acme,
      state: EnrollmentTokenState.PENDING,
      createTime: { seconds: nowSeconds, nanos: 0 },
      expireTime: { seconds: nowSeconds + 3_600n, nanos: 0 },
      tokenPrefix: `ose_${String(index).padStart(4, "0")}`,
    }),
  );
  return Array.from({ length: PAGE_COUNT }, (_, page) =>
    tokens.slice(page * PAGE_SIZE, (page + 1) * PAGE_SIZE),
  );
}

/** Serves the five pending pages in order with numeric continuation tokens. */
function pagedTransport(): Transport {
  const mock = createMockTransport();
  const pages = pendingPages();
  return {
    ...mock,
    async unary(method, ...rest) {
      if (method.name !== "ListEnrollmentTokens") {
        return mock.unary(method, ...rest);
      }
      const request = rest[3] as ListEnrollmentTokensRequest;
      const pageIndex =
        request.pageToken === "" ? 0 : Number(request.pageToken);
      const next = pageIndex + 1;
      // The mock rejects a continuation token of another shape, so only its
      // response envelope is reused for the synthetic pages.
      const response = await mock.unary(
        method,
        rest[0],
        rest[1],
        rest[2],
        { ...request, pageToken: "" } as unknown as (typeof rest)[3],
        rest[4],
      );
      return {
        ...response,
        message: create(ListEnrollmentTokensResponseSchema, {
          tokens: pages[pageIndex] ?? [],
          nextPageToken: next < pages.length ? String(next) : "",
        }) as unknown as typeof response.message,
      };
    },
  };
}

async function pickGerman() {
  await act(async () => {
    fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
  });
  const option = await screen.findByRole("option", { name: "Deutsch" }, WAIT);
  await act(async () => {
    fireEvent.click(option);
  });
}

describe("enrollment token filter counts", () => {
  test(
    "formats both counts in the selected language across five loaded pages",
    async () => {
      const initial = await loadInitialLanguage(["en"]);
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
        transport: pagedTransport(),
        wrap: (console) => (
          <I18nProvider initial={initial}>{console}</I18nProvider>
        ),
      });

      const list = await screen.findByRole(
        "list",
        { name: "Enrollment tokens" },
        WAIT,
      );
      await waitFor(
        () => expect(list.children).toHaveLength(TOKEN_COUNT),
        WAIT,
      );
      expect(
        screen.getByRole("radio", { name: "All tokens (1,000)" }),
      ).toBeTruthy();
      expect(
        screen.getByRole("radio", { name: "Active (1,000)" }),
      ).toBeTruthy();

      await pickGerman();
      expect(
        await screen.findByRole("radio", { name: "Alle Token (1.000)" }, WAIT),
      ).toBeTruthy();
      expect(screen.getByRole("radio", { name: "Aktiv (1.000)" })).toBeTruthy();
      expect(
        screen.queryByRole("radio", { name: "Alle Token (1000)" }),
      ).toBeNull();
      expect(screen.queryByRole("radio", { name: "Aktiv (1000)" })).toBeNull();
    },
    TEST_TIMEOUT_MS,
  );
});
