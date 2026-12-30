// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

afterEach(() => {
  cleanup();
});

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
      screen.getByRole("radio", { name: /^Snapshots \(\d+\)$/ }),
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("radio", { name: "Templates (—)" }));
    await screen.findByText(/OwnSand is not available right now/);
    failTemplates = false;
    fireEvent.click(screen.getAllByRole("button", { name: "Try again" })[0]!);

    await waitFor(() =>
      expect(screen.getByRole("radio", { name: "Templates (0)" })).toBeTruthy(),
    );
  });
});
