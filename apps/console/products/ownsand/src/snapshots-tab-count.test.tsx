// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
} from "./test-support.tsx";

afterEach(() => {
  cleanup();
});

/** Serves an empty first page for `emptyMethod` and the mock rows otherwise. */
function emptyListTransport(
  mock: Transport,
  emptyMethod: "ListSnapshots" | "ListTemplates",
): Transport {
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name !== emptyMethod) return response;
      return emptyMethod === "ListSnapshots"
        ? {
            ...response,
            message: { ...response.message, snapshots: [], nextPageToken: "" },
          }
        : {
            ...response,
            message: { ...response.message, templates: [], nextPageToken: "" },
          };
    },
  };
}

describe("Snapshots tab counts", () => {
  test("distinguishes a failed template read from a successfully empty list", async () => {
    const mock = createMockTransport();
    let failTemplates = true;
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "ListTemplates") {
          if (failTemplates) {
            throw new ConnectError("templates unavailable", Code.Unavailable);
          }
          const response = await mock.unary(method, ...rest);
          return {
            ...response,
            message: { ...response.message, templates: [], nextPageToken: "" },
          };
        }
        return mock.unary(method, ...rest);
      },
    };

    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport });

    expect(
      await screen.findByRole("radio", { name: "Templates (—)" }),
    ).toBeTruthy();
    expect(
      await screen.findByRole("radio", { name: "Snapshots (1)" }),
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("radio", { name: "Templates (—)" }));
    await screen.findByText(/OwnSand is not available right now/);
    failTemplates = false;
    fireEvent.click(screen.getAllByRole("button", { name: "Try again" })[0]!);

    await waitFor(() =>
      expect(screen.getByRole("radio", { name: "Templates (0)" })).toBeTruthy(),
    );
  });

  test("keeps the template count unknown while the inactive list is pending or failed", async () => {
    let holdInactive = true;
    const held = holdingTransport(
      ["ListTemplates"],
      (name) => {
        if (name !== "ListTemplates" || !holdInactive) return false;
        holdInactive = false;
        return true;
      },
      emptyListTransport(createMockTransport(), "ListSnapshots"),
    );
    onFixtureTeardown(held.releaseAll);
    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
      transport: held.transport,
    });

    expect(
      await screen.findByRole("radio", { name: "Snapshots (0)" }),
    ).toBeTruthy();
    await waitFor(() => expect(held.calls.ListTemplates?.length).toBe(1));
    expect(screen.getByRole("radio", { name: "Templates (—)" })).toBeTruthy();
    expect(screen.queryByText(/Something went wrong/)).toBeNull();

    held.calls.ListTemplates![0]!.settle(
      new ConnectError("templates failed", Code.Internal),
    );
    await settle();
    expect(screen.getByRole("radio", { name: "Templates (—)" })).toBeTruthy();
    expect(screen.queryByText(/Something went wrong/)).toBeNull();

    fireEvent.click(screen.getByRole("radio", { name: "Templates (—)" }));
    expect(await screen.findByText(/Something went wrong/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));

    expect(
      await screen.findByRole("radio", { name: "Templates (1)" }),
    ).toBeTruthy();
    expect(screen.getByText("node-24-toolchain")).toBeTruthy();
  });

  test("keeps the snapshot count unknown while the inactive list is pending or failed", async () => {
    let holdInactive = true;
    const held = holdingTransport(
      ["ListSnapshots"],
      (name) => {
        if (name !== "ListSnapshots" || !holdInactive) return false;
        holdInactive = false;
        return true;
      },
      emptyListTransport(createMockTransport(), "ListTemplates"),
    );
    onFixtureTeardown(held.releaseAll);
    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`, {
      transport: held.transport,
    });

    expect(
      await screen.findByRole("radio", { name: "Templates (0)" }),
    ).toBeTruthy();
    await waitFor(() => expect(held.calls.ListSnapshots?.length).toBe(1));
    expect(screen.getByRole("radio", { name: "Snapshots (—)" })).toBeTruthy();
    expect(screen.queryByText(/Something went wrong/)).toBeNull();

    held.calls.ListSnapshots![0]!.settle(
      new ConnectError("snapshots failed", Code.Internal),
    );
    await settle();
    expect(screen.getByRole("radio", { name: "Snapshots (—)" })).toBeTruthy();
    expect(screen.queryByText(/Something went wrong/)).toBeNull();

    fireEvent.click(screen.getByRole("radio", { name: "Snapshots (—)" }));
    expect(await screen.findByText(/Something went wrong/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));

    expect(
      await screen.findByRole("radio", { name: "Snapshots (1)" }),
    ).toBeTruthy();
  });
});
