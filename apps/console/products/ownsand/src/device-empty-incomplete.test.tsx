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
import { onFixtureTeardown, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const DEVICES = `/orgs/${MOCK_IDS.acme}/devices`;
const CONTINUATION_TOKEN = "next-page";

afterEach(() => {
  cleanup();
});

/** How the continuation request of the scripted inventory behaves. */
type Continuation = "holding" | "fail" | "recover";

/**
 * A control plane whose ListDevices returns an empty first page with a
 * continuation token. The continuation waits while the state holds it, fails
 * with an internal error while it fails, and returns the two seeded devices
 * once it recovers.
 */
function scriptedInventory() {
  const mock = createMockTransport();
  const state = {
    tokens: [] as string[],
    phase: "holding" as Continuation,
    release: undefined as (() => void) | undefined,
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name !== "ListDevices") return mock.unary(method, ...rest);
      const input = rest[3] as { pageSize: number; pageToken: string };
      state.tokens.push(input.pageToken);
      if (input.pageToken === "") {
        const response = await mock.unary(method, ...rest);
        return {
          ...response,
          message: {
            ...response.message,
            devices: [],
            nextPageToken: CONTINUATION_TOKEN,
          } as typeof response.message,
        };
      }
      if (state.phase === "holding") {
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
      // Read the first page of the mock so the recovered continuation returns
      // both seeded devices.
      return mock.unary(
        method,
        rest[0],
        rest[1],
        rest[2],
        { ...input, pageToken: "" } as never,
        rest[4],
      );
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

describe("the OwnSand devices empty state", () => {
  test("waits for the inventory to complete before showing the onboarding prompt", async () => {
    const { transport, state, release } = scriptedInventory();
    renderConsole(DEVICES, { transport });

    await waitFor(
      () => expect(state.tokens).toEqual(["", CONTINUATION_TOKEN]),
      WAIT,
    );
    expect(
      await screen.findByText("Loading more devices", {}, WAIT),
    ).toBeTruthy();
    expect(screen.queryByText("No devices yet")).toBeNull();
    expect(screen.getAllByRole("link", { name: "Add a device" })).toHaveLength(
      1,
    );
    expect(screen.queryByRole("region", { name: "Device list" })).toBeNull();

    await act(async () => {
      state.phase = "fail";
      release();
    });
    await screen.findByText("Some devices are not shown yet.", {}, WAIT);
    expect(
      await screen.findByRole("button", { name: "Try again" }, WAIT),
    ).toBeTruthy();
    expect(screen.queryByText("No devices yet")).toBeNull();
    expect(screen.queryByText("Loading more devices")).toBeNull();
    expect(screen.getAllByRole("link", { name: "Add a device" })).toHaveLength(
      1,
    );

    state.phase = "recover";
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    });
    const table = await screen.findByRole("table", {}, WAIT);
    await waitFor(
      () => expect(within(table).getAllByRole("link")).toHaveLength(2),
      WAIT,
    );
    expect(state.tokens).toEqual(["", CONTINUATION_TOKEN, CONTINUATION_TOKEN]);
    expect(screen.queryByText("No devices yet")).toBeNull();
    expect(screen.queryByText("Some devices are not shown yet.")).toBeNull();
    expect(screen.queryByText("Loading more devices")).toBeNull();
    expect(screen.getAllByRole("link", { name: "Add a device" })).toHaveLength(
      1,
    );
  });
});
