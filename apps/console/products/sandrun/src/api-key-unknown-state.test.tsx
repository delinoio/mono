// SPDX-License-Identifier: Apache-2.0
// A state from a newer server cannot be classified. The Active filter must
// not claim that every key is expired or revoked when such a key is present.
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import { ListApiKeysResponseSchema } from "@delino/sandrun-protos/v1/api_key_pb";
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
} from "./test-support.tsx";

/** A state that no enum of this console defines, as a newer server can send. */
const NEWER_STATE = 99;
const ORGANIZATION_ID = MOCK_IDS.northwind;

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("API key active filter with an unknown state", () => {
  test("does not declare every key expired or revoked when a state is unknown", async () => {
    const mock = createMockTransport();
    const createdAt = timestampFromMs(Date.now() - 60_000);
    const keys = [
      {
        apiKeyId: "0193b000-0000-7000-8000-0000000000d1",
        organizationId: ORGANIZATION_ID,
        name: "newer-state-key",
        displayPrefix: "sandrun_new1",
        state: NEWER_STATE as ApiKeyState,
        createdAt,
      },
      {
        apiKeyId: "0193b000-0000-7000-8000-0000000000d2",
        organizationId: ORGANIZATION_ID,
        name: "expired-key",
        displayPrefix: "sandrun_exp1",
        state: ApiKeyState.EXPIRED,
        createdAt,
      },
      {
        apiKeyId: "0193b000-0000-7000-8000-0000000000d3",
        organizationId: ORGANIZATION_ID,
        name: "revoked-key",
        displayPrefix: "sandrun_rev1",
        state: ApiKeyState.REVOKED,
        createdAt,
      },
    ];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (method.name !== "ListApiKeys") return response;
        return {
          ...response,
          message: create(ListApiKeysResponseSchema, {
            apiKeys: keys,
            nextPageToken: "",
          }) as never,
        };
      },
    };

    renderConsole(`/orgs/${ORGANIZATION_ID}/api-keys`, { transport });

    // The All keys view shows every key, including the unknown state.
    const list = await screen.findByRole("list", { name: "Personal API keys" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(3);
    expect(within(list).getByText("newer-state-key · Unknown")).toBeTruthy();
    expect(within(list).getByText("expired-key · Expired")).toBeTruthy();
    expect(within(list).getByText("revoked-key · Revoked")).toBeTruthy();

    const filterGroup = screen.getByRole("radiogroup", {
      name: "API key state",
    });
    await click(within(filterGroup).getByRole("radio", { name: "Active" }));

    expect(screen.getByText("No known active personal API keys")).toBeTruthy();
    expect(
      screen.getByText(
        "At least one key has an unknown status, so the full list cannot be classified. You can create a new key above.",
      ),
    ).toBeTruthy();
    expect(screen.queryByText("No active personal API keys")).toBeNull();
    expect(
      screen.queryByText(
        "All of your keys are expired or revoked. You can create a new key above.",
      ),
    ).toBeNull();
  });
});
