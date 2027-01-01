// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  TimestampSchema,
  type Timestamp,
  timestampFromMs,
} from "@bufbuild/protobuf/wkt";
import { type GetBillingUsageResponse } from "@delino/ownsand-protos/v1/billing_pb";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createQueryClient } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";
import {
  MAX_TIMER_DELAY_MS,
  nextUtcMonthStartMs,
  rolloverTimerDelayMs,
  useUtcMonthRollover,
  utcMonthStartMs,
} from "./usage-rollover.ts";

const WAIT = { timeout: 10_000 };
/** How long before the boundary the integration tests start their clock. */
const LEAD_MS = 1_500;
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;
const JANUARY_MS = Date.UTC(2027, 0, 1);
const DECEMBER = timestampFromMs(Date.UTC(2026, 11, 1));
const JANUARY = timestampFromMs(JANUARY_MS);
// Seconds beyond the range of a JavaScript date.
const UNUSABLE = create(TimestampSchema, { seconds: 9_000_000_000_000_000n });

/**
 * A transport whose GetBillingUsage reports the UTC month of the synthetic
 * clock, counts its requests, and fails with `unavailable` while
 * `state.failUsage` is set. The first usage cost differs by month so a test
 * can tell the responses apart.
 */
function clockTransport(
  firstUsageGate?: Promise<void>,
  monthStart: (inJanuary: boolean) => Timestamp | undefined = (inJanuary) =>
    inJanuary ? JANUARY : DECEMBER,
) {
  const mock = createMockTransport();
  const state = { usageCalls: 0, failUsage: false };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name !== "GetBillingUsage") return mock.unary(method, ...rest);
      state.usageCalls += 1;
      const inJanuary = Date.now() >= JANUARY_MS;
      if (state.usageCalls === 1) await firstUsageGate;
      if (state.failUsage) {
        throw new ConnectError("usage is unavailable", Code.Unavailable);
      }
      const response = await mock.unary(method, ...rest);
      const message = response.message as GetBillingUsageResponse;
      return {
        ...response,
        message: {
          ...message,
          monthStart: monthStart(inJanuary),
          // January starts with no usage, so the meter rows change too.
          meterUsages: inJanuary
            ? message.meterUsages.map((u) => ({
                ...u,
                quantity: 0n,
                amountUsdMicros: 0n,
              }))
            : message.meterUsages,
        },
      } as unknown as typeof response;
    },
  };
  return { transport, state };
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
  rs.useRealTimers();
});

const billing = () => screen.findByRole("region", { name: "Billing" });

/**
 * Freezes the clock `LEAD_MS` before the boundary. Only the clock is
 * synthetic: the timers stay real, because the console and React Query need
 * them to load. The rollover timer fires after the lead time, finds the
 * frozen clock before the boundary and re-arms, until a test moves the clock.
 */
function freezeClockBeforeBoundary(boundaryMs = JANUARY_MS) {
  rs.useFakeTimers({ toFake: ["Date"] });
  rs.setSystemTime(boundaryMs - LEAD_MS);
}

/** Moves the frozen clock past the boundary; the next timer then fires. */
function crossBoundary() {
  rs.setSystemTime(JANUARY_MS + 5_000);
}

/** Shows another settings tab, which unmounts the Billing & Usage section. */
async function showSettingsTab(name: string) {
  await act(async () => {
    fireEvent.click(screen.getByRole("radio", { name }));
  });
}

describe("the billing usage at a UTC month boundary", () => {
  test(
    "requests usage again after the boundary and moves the label, cost and meter rows",
    async () => {
      freezeClockBeforeBoundary();
      const { transport, state } = clockTransport();
      renderConsole(SETTINGS, { transport });
      const content = within(await billing());
      await content.findByRole(
        "table",
        { name: "Usage in December 2026 (UTC)" },
        WAIT,
      );
      expect(state.usageCalls).toBe(1);
      expect(content.getByText("Cost in December 2026 (UTC)")).toBeTruthy();
      const decemberCosts = within(content.getByRole("table"))
        .getAllByRole("row")
        .slice(1)
        .map((row) => within(row).getAllByRole("cell").at(-1)!.textContent);
      expect(decemberCosts.some((cost) => !/^0 credits$/.test(cost!))).toBe(
        true,
      );

      // Crossing the boundary requests usage without any user interaction.
      crossBoundary();
      await waitFor(() => expect(state.usageCalls).toBe(2), WAIT);
      await content.findByRole(
        "table",
        { name: "Usage in January 2027 (UTC)" },
        WAIT,
      );
      expect(content.getByText("Cost in January 2027 (UTC)")).toBeTruthy();
      expect(content.queryByText("Cost in December 2026 (UTC)")).toBeNull();
      const januaryCosts = within(content.getByRole("table"))
        .getAllByRole("row")
        .slice(1)
        .map((row) => within(row).getAllByRole("cell").at(-1)!.textContent);
      expect(januaryCosts).toHaveLength(decemberCosts.length);
      for (const cost of januaryCosts) expect(cost).toMatch(/^0 credits$/);
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "loads current-month usage after the initial pre-boundary read finishes",
    async () => {
      freezeClockBeforeBoundary();
      let releaseFirstUsage!: () => void;
      const firstUsageGate = new Promise<void>((resolve) => {
        releaseFirstUsage = resolve;
      });
      const { transport, state } = clockTransport(firstUsageGate);
      renderConsole(SETTINGS, { transport });
      const content = within(await billing());
      await waitFor(() => expect(state.usageCalls).toBe(1), WAIT);

      crossBoundary();
      // The rollover timer fires while the first query is still pending.
      await new Promise((resolve) => setTimeout(resolve, LEAD_MS + 250));
      expect(state.usageCalls).toBe(1);
      releaseFirstUsage();

      await content.findByRole(
        "table",
        { name: "Usage in December 2026 (UTC)" },
        WAIT,
      );
      await waitFor(() => expect(state.usageCalls).toBe(2), WAIT);
      await content.findByRole(
        "table",
        { name: "Usage in January 2027 (UTC)" },
        WAIT,
      );
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keeps the previous response labeled with its own month when the boundary read fails, and retry recovers",
    async () => {
      freezeClockBeforeBoundary();
      const { transport, state } = clockTransport();
      renderConsole(SETTINGS, { transport });
      const content = within(await billing());
      await content.findByRole(
        "table",
        { name: "Usage in December 2026 (UTC)" },
        WAIT,
      );

      state.failUsage = true;
      crossBoundary();
      await waitFor(() => expect(state.usageCalls).toBe(2), WAIT);
      const retry = await content.findByRole(
        "button",
        { name: "Try again" },
        WAIT,
      );
      expect(
        content.getByRole("table", { name: "Usage in December 2026 (UTC)" }),
      ).toBeTruthy();
      expect(content.getByText("Cost in December 2026 (UTC)")).toBeTruthy();
      expect(content.queryByText(/January 2027/)).toBeNull();

      state.failUsage = false;
      await act(async () => {
        retry.click();
      });
      await content.findByRole(
        "table",
        { name: "Usage in January 2027 (UTC)" },
        WAIT,
      );
      expect(content.getByText("Cost in January 2027 (UTC)")).toBeTruthy();
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "requests the new month when Billing & Usage is reopened while the cached response is still fresh",
    async () => {
      freezeClockBeforeBoundary();
      const { transport, state } = clockTransport();
      renderConsole(SETTINGS, {
        transport,
        // The console keeps usage fresh for a while, and another settings tab
        // unmounts the billing section and ends its rollover timer.
        queryClient: createQueryClient(),
      });
      const content = within(await billing());
      await content.findByRole(
        "table",
        { name: "Usage in December 2026 (UTC)" },
        WAIT,
      );
      expect(state.usageCalls).toBe(1);

      await showSettingsTab("General & Policy");
      await waitFor(
        () =>
          expect(screen.queryByRole("region", { name: "Billing" })).toBeNull(),
        WAIT,
      );
      crossBoundary();
      // The section is unmounted, so no request follows the boundary.
      await new Promise((resolve) => setTimeout(resolve, LEAD_MS + 250));
      expect(state.usageCalls).toBe(1);

      await showSettingsTab("Billing & Usage");
      const reopened = within(await billing());
      await waitFor(() => expect(state.usageCalls).toBe(2), WAIT);
      await reopened.findByRole(
        "table",
        { name: "Usage in January 2027 (UTC)" },
        WAIT,
      );
      expect(reopened.getByText("Cost in January 2027 (UTC)")).toBeTruthy();
      expect(reopened.queryByText("Cost in December 2026 (UTC)")).toBeNull();
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  for (const [name, monthStart] of [
    ["is absent", undefined],
    ["is outside the range of a date", UNUSABLE],
  ] as const) {
    test(
      `requests usage at the boundary when the response month ${name}`,
      async () => {
        freezeClockBeforeBoundary();
        const { transport, state } = clockTransport(
          undefined,
          () => monthStart,
        );
        renderConsole(SETTINGS, { transport });
        const content = within(await billing());
        await content.findByRole("table", { name: "Usage" }, WAIT);
        expect(content.getByText("Cost this month")).toBeTruthy();
        expect(state.usageCalls).toBe(1);

        // The response names no month, so the mounted boundary refresh cannot
        // compare months and must still request usage.
        crossBoundary();
        await waitFor(() => expect(state.usageCalls).toBe(2), WAIT);
        // January starts with no usage, so the refreshed rows change to zero.
        await waitFor(() => {
          const costs = within(content.getByRole("table"))
            .getAllByRole("row")
            .slice(1)
            .map((row) => within(row).getAllByRole("cell").at(-1)!.textContent);
          expect(costs.length).toBeGreaterThan(0);
          for (const cost of costs) expect(cost).toMatch(/^0 credits$/);
        }, WAIT);
      },
      3 * WAIT.timeout + TEST_SETUP_MS,
    );
  }
});

/** A component that only runs the rollover hook. */
function RolloverProbe(props: { enabled: boolean; onRollover: () => void }) {
  useUtcMonthRollover(props.enabled, props.onRollover);
  return null;
}

describe("the UTC month rollover hook", () => {
  const DAY_MS = 24 * 3_600_000;

  beforeEach(() => {
    rs.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"] });
  });

  async function advance(ms: number) {
    await act(async () => {
      await rs.advanceTimersByTimeAsync(ms);
    });
  }

  test("calls back once at each boundary and re-arms a wait beyond the setTimeout limit", async () => {
    // 31 days to the boundary exceed the 24.8 days of one timer.
    rs.setSystemTime(Date.UTC(2026, 11, 1));
    const onRollover = rs.fn();
    render(<RolloverProbe enabled onRollover={onRollover} />);

    await advance(27 * DAY_MS);
    expect(onRollover).toHaveBeenCalledTimes(0);
    await advance(4 * DAY_MS - 1_000);
    expect(onRollover).toHaveBeenCalledTimes(0);
    await advance(2_000);
    expect(onRollover).toHaveBeenCalledTimes(1);

    // The same month does not call again; the next boundary does.
    await advance(20 * DAY_MS);
    expect(onRollover).toHaveBeenCalledTimes(1);
    await advance(12 * DAY_MS);
    expect(onRollover).toHaveBeenCalledTimes(2);
  });

  test("starts no timer while disabled and clears the timer when disabled or unmounted", async () => {
    rs.setSystemTime(JANUARY_MS - 30_000);
    const onRollover = rs.fn();
    const view = render(
      <RolloverProbe enabled={false} onRollover={onRollover} />,
    );
    expect(rs.getTimerCount()).toBe(0);

    view.rerender(<RolloverProbe enabled onRollover={onRollover} />);
    expect(rs.getTimerCount()).toBe(1);
    view.rerender(<RolloverProbe enabled={false} onRollover={onRollover} />);
    expect(rs.getTimerCount()).toBe(0);

    view.rerender(<RolloverProbe enabled onRollover={onRollover} />);
    view.unmount();
    expect(rs.getTimerCount()).toBe(0);
    await advance(60_000);
    expect(onRollover).toHaveBeenCalledTimes(0);
  });

  test("calls the latest callback without a second timer", async () => {
    rs.setSystemTime(JANUARY_MS - 30_000);
    const first = rs.fn();
    const second = rs.fn();
    const view = render(<RolloverProbe enabled onRollover={first} />);
    view.rerender(<RolloverProbe enabled onRollover={second} />);
    expect(rs.getTimerCount()).toBe(1);
    await advance(31_000);
    expect(first).toHaveBeenCalledTimes(0);
    expect(second).toHaveBeenCalledTimes(1);
  });
});

describe("the UTC month rollover helpers", () => {
  test("finds the start of the next UTC month", () => {
    expect(nextUtcMonthStartMs(Date.UTC(2026, 11, 31, 23, 59, 59, 999))).toBe(
      JANUARY_MS,
    );
    expect(nextUtcMonthStartMs(JANUARY_MS)).toBe(Date.UTC(2027, 1, 1));
    expect(nextUtcMonthStartMs(Date.UTC(2027, 1, 28, 12))).toBe(
      Date.UTC(2027, 2, 1),
    );
  });

  test("finds the start of the UTC month that contains an instant", () => {
    expect(utcMonthStartMs(Date.UTC(2026, 11, 31, 23, 59, 59, 999))).toBe(
      Date.UTC(2026, 11, 1),
    );
    expect(utcMonthStartMs(JANUARY_MS)).toBe(JANUARY_MS);
    expect(utcMonthStartMs(Date.UTC(2027, 1, 28, 12))).toBe(
      Date.UTC(2027, 1, 1),
    );
  });

  test("caps a long wait at the setTimeout limit and never waits less than 1 ms", () => {
    expect(rolloverTimerDelayMs(0, 1_000)).toBe(1_000);
    expect(rolloverTimerDelayMs(0, 40 * 24 * 3_600_000)).toBe(
      MAX_TIMER_DELAY_MS,
    );
    expect(rolloverTimerDelayMs(1_000, 1_000)).toBe(1);
    expect(rolloverTimerDelayMs(2_000, 1_000)).toBe(1);
  });
});
