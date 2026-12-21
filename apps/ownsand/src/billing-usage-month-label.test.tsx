// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  type Timestamp,
  TimestampSchema,
  timestampFromMs,
} from "@bufbuild/protobuf/wkt";
import { create } from "@bufbuild/protobuf";
import {
  BillingService,
  type GetBillingUsageResponse,
} from "@delino/ownsand-protos/v1/billing_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;
const CATALOGS: Record<string, Record<string, string>> = {
  en,
  ko,
  ja,
  "zh-Hans": zhHans,
  es,
  fr,
  de,
  "pt-BR": ptBR,
};
const NOVEMBER_MS = Date.UTC(2026, 10, 1);
const NOVEMBER = timestampFromMs(NOVEMBER_MS);
const DECEMBER = timestampFromMs(Date.UTC(2026, 11, 1));
// Seconds beyond the range of a JavaScript date.
const UNUSABLE = create(TimestampSchema, { seconds: 9_000_000_000_000_000n });

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/**
 * A transport whose GetBillingUsage reports the month in `state.monthStart`
 * (the month is omitted when it is undefined) and fails with `unavailable`
 * while `state.failUsage` is set.
 */
function monthTransport(monthStart: Timestamp | undefined) {
  const mock = createMockTransport();
  const state = {
    monthStart,
    failUsage: false,
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name !== "GetBillingUsage") return mock.unary(method, ...rest);
      if (state.failUsage) {
        throw new ConnectError("usage is unavailable", Code.Unavailable);
      }
      const response = await mock.unary(method, ...rest);
      const message = response.message as GetBillingUsageResponse;
      return {
        ...response,
        message: { ...message, monthStart: state.monthStart },
      } as unknown as typeof response;
    },
  };
  return { transport, state };
}

const billing = () => screen.findByRole("region", { name: "Billing" });

function refreshUsage(queryClient: QueryClient) {
  return act(() =>
    queryClient.invalidateQueries({
      queryKey: createConnectQueryKey({
        schema: BillingService.method.getBillingUsage,
        cardinality: undefined,
      }),
    }),
  );
}

async function settleUsage(ms = 50) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

describe("the billing usage month", () => {
  test(
    "names the table and the cost for the same returned UTC month",
    async () => {
      const { transport } = monthTransport(NOVEMBER);
      renderConsole(SETTINGS, { transport });
      const content = within(await billing());
      expect(
        await content.findByRole(
          "table",
          { name: "Usage in November 2026 (UTC)" },
          WAIT,
        ),
      ).toBeTruthy();
      expect(content.getByText("Cost in November 2026 (UTC)")).toBeTruthy();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  for (const lang of ["en", "ko", "ja", "zh-Hans", "es", "fr", "de", "pt-BR"]) {
    test(`the ${lang} catalog names the table with the month and a fallback without one`, () => {
      const messages = CATALOGS[lang]!;
      const month = new Date(NOVEMBER_MS).toLocaleDateString(lang, {
        month: "long",
        year: "numeric",
        timeZone: "UTC",
      });
      const named = messages["billing.usageTableInMonth"]!;
      expect(named.match(/\{[a-zA-Z]+\}/g)).toEqual(["{month}"]);
      expect(named.replace("{month}", month)).toContain(month);
      expect(messages["billing.costInMonth"]!.match(/\{[a-zA-Z]+\}/g)).toEqual([
        "{month}",
      ]);
      // The fallback claims no month, so it takes no placeholder and is
      // not the old "this month" wording.
      const fallback = messages["billing.usageTable"]!;
      expect(fallback).not.toContain("{");
      expect(fallback).toBe(messages["billing.usage"]!);
    });
  }

  for (const [name, monthStart] of [
    ["is absent", undefined],
    ["is outside the range of a date", UNUSABLE],
  ] as const) {
    test(
      `uses names that claim no month when the month ${name}`,
      async () => {
        const { transport } = monthTransport(monthStart);
        renderConsole(SETTINGS, { transport });
        const content = within(await billing());
        expect(
          await content.findByRole("table", { name: "Usage" }, WAIT),
        ).toBeTruthy();
        expect(content.getByText("Cost this month")).toBeTruthy();
        expect(content.queryByText(/\(UTC\)/)).toBeNull();
      },
      WAIT.timeout + TEST_SETUP_MS,
    );
  }

  test(
    "keeps both on the shown month while a refresh across the month boundary fails, then moves both",
    async () => {
      const { transport, state } = monthTransport(NOVEMBER);
      const queryClient = new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      });
      renderConsole(SETTINGS, { transport, queryClient });
      const content = within(await billing());
      await content.findByRole(
        "table",
        { name: "Usage in November 2026 (UTC)" },
        WAIT,
      );

      // The server crossed into December, and the refresh fails: the console
      // keeps the same-account November usage, so both names stay November.
      state.monthStart = DECEMBER;
      state.failUsage = true;
      await refreshUsage(queryClient);
      const retry = await content.findByRole(
        "button",
        { name: "Try again" },
        WAIT,
      );
      expect(
        content.getByRole("table", { name: "Usage in November 2026 (UTC)" }),
      ).toBeTruthy();
      expect(content.getByText("Cost in November 2026 (UTC)")).toBeTruthy();
      expect(content.queryByText("Cost in December 2026 (UTC)")).toBeNull();

      // A completed refresh moves both to December.
      state.failUsage = false;
      await act(async () => {
        fireEvent.click(retry);
      });
      await content.findByRole(
        "table",
        { name: "Usage in December 2026 (UTC)" },
        WAIT,
      );
      await settleUsage();
      expect(content.getByText("Cost in December 2026 (UTC)")).toBeTruthy();
      expect(content.queryByText("Cost in November 2026 (UTC)")).toBeNull();
      expect(
        content.queryByRole("table", { name: "Usage in November 2026 (UTC)" }),
      ).toBeNull();
    },
    2 * WAIT.timeout + TEST_SETUP_MS,
  );
});
