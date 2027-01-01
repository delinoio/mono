// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { onFixtureTeardown, renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const DEVICES = `/orgs/${MOCK_IDS.acme}/devices`;

afterEach(() => {
  cleanup();
});

/** How the second ListDevices page behaves. */
type Phase = "hold-fail" | "fail" | "hold-retry" | "recover";

/**
 * A control plane with 201 devices. The first page returns 200 devices and a
 * continuation token. The continuation waits while the test holds it, fails
 * with an internal error in the fail phase, and returns the last device once
 * the test recovers it.
 */
function scriptedInventory() {
  const mock = createMockTransport({ extraDevices: 199 });
  const state = {
    tokens: [] as string[],
    phase: "hold-fail" as Phase,
    release: undefined as (() => void) | undefined,
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name !== "ListDevices") return mock.unary(method, ...rest);
      const input = rest[3] as { pageToken: string };
      if (input.pageToken === "") return mock.unary(method, ...rest);
      state.tokens.push(input.pageToken);
      if (state.phase === "hold-fail" || state.phase === "hold-retry") {
        // Workaround: the console tsconfig lib lacks Promise.withResolvers.
        // Remove this wrapper when the lib target includes ES2024.
        await new Promise<void>((resolve) => {
          state.release = resolve;
        });
        state.release = undefined;
      }
      if (state.phase === "fail") {
        throw new ConnectError("inventory failed", Code.Internal);
      }
      return mock.unary(method, ...rest);
    },
  };
  const release = () => {
    state.release?.();
  };
  onFixtureTeardown(() => {
    state.phase = "fail";
    release();
  });
  return { transport, state, release };
}

describe("the OwnSand device inventory retry", () => {
  test("shows progress and keeps Try again busy while the failed page retries", async () => {
    const { transport, state, release } = scriptedInventory();
    renderConsole(DEVICES, { transport });

    const table = await screen.findByRole("table", {}, WAIT);
    await waitFor(
      () => expect(within(table).getAllByRole("link")).toHaveLength(200),
      WAIT,
    );
    await waitFor(() => expect(state.release).toBeDefined(), WAIT);
    expect(
      (await screen.findByText("Loading more devices", {}, WAIT)).getAttribute(
        "role",
      ),
    ).toBe("status");

    await act(async () => {
      state.phase = "fail";
      release();
    });
    await screen.findByText("Some devices are not shown yet.", {}, WAIT);
    const retry = await screen.findByRole(
      "button",
      { name: "Try again" },
      WAIT,
    );
    expect(retry.getAttribute("aria-busy")).toBeNull();
    expect(within(table).getAllByRole("link")).toHaveLength(200);

    state.phase = "hold-retry";
    retry.focus();
    // A click event is what Enter produces on a native button.
    fireEvent.keyDown(retry, { key: "Enter" });
    fireEvent.click(retry);
    await waitFor(() => {
      expect(state.release).toBeDefined();
      expect(screen.getByText("Loading more devices")).toBeTruthy();
      const pending = screen.getByRole("button", { name: "Try again" });
      expect(pending.getAttribute("aria-busy")).toBe("true");
      expect(pending.getAttribute("aria-disabled")).toBe("true");
    }, WAIT);
    expect(within(table).getAllByRole("link")).toHaveLength(200);
    expect(state.tokens).toHaveLength(2);

    fireEvent.keyDown(screen.getByRole("button", { name: "Try again" }), {
      key: "Enter",
    });
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await settle(50);
    expect(state.tokens).toHaveLength(2);

    await act(async () => {
      state.phase = "recover";
      release();
    });
    await waitFor(() => {
      expect(within(table).getAllByRole("link")).toHaveLength(201);
      expect(screen.queryByText("Some devices are not shown yet.")).toBeNull();
      expect(screen.queryByText("Loading more devices")).toBeNull();
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    }, WAIT);
    expect(state.tokens).toHaveLength(2);
  });
});
