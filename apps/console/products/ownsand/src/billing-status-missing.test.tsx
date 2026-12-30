// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import { GetBillingStatusResponseSchema } from "@delino/ownsand-protos/v1/billing_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** The mock API, except that GetBillingStatus succeeds with an empty message. */
function emptyStatusTransport(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name !== "GetBillingStatus") return response;
      return {
        ...response,
        message: create(
          GetBillingStatusResponseSchema,
          {},
        ) as typeof response.message,
      };
    },
  };
}

describe("billing status without an association", () => {
  test("keeps the association unknown and offers no link action", async () => {
    renderConsole(SETTINGS, { transport: emptyStatusTransport() });

    const alert = await screen.findByText(/Something went wrong/, {}, WAIT);
    expect(alert.textContent).toContain("Something went wrong");
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(screen.queryByText(/No billing account is linked/)).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Link a billing account" }),
    ).toBeNull();
    expect(
      screen.queryByRole("dialog", { name: "Link a billing account" }),
    ).toBeNull();
  });
});
