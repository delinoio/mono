// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen } from "@testing-library/react";
import { type Transport } from "@connectrpc/connect";
import {
  type GetSandboxResponse,
  type ListSandboxesResponse,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

afterEach(cleanup);

const labels = { "ab=c": "z", "back\\slash": "x=y" };

function transportWithAmbiguousLabels(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name === "GetSandbox") {
        const { sandbox } = response.message as GetSandboxResponse;
        if (sandbox) sandbox.labels = labels;
      }
      if (method.name === "ListSandboxes") {
        const { sandboxes } = response.message as ListSandboxesResponse;
        for (const sandbox of sandboxes) sandbox.labels = labels;
      }
      return response;
    },
  };
}

function expectEscapedLabels() {
  expect(screen.getAllByText("ab\\=c=z").length).toBeGreaterThan(0);
  expect(screen.getAllByText("back\\\\slash=x\\=y").length).toBeGreaterThan(0);
}

describe("sandbox label display", () => {
  test("escapes key and value separators in the sandbox list", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: transportWithAmbiguousLabels(),
    });

    await screen.findAllByText("ab\\=c=z");
    expectEscapedLabels();
  });

  test("escapes key and value separators in sandbox details", async () => {
    renderConsole(
      `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
      { transport: transportWithAmbiguousLabels() },
    );

    await screen.findAllByText("ab\\=c=z");
    expectEscapedLabels();
  });
});
