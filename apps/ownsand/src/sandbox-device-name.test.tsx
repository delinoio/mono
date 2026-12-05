// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { cleanup, screen, waitFor } from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
/** Budget for the extra `waitFor` in the fallback case; finite and explicit. */
const HREF_WAIT = { timeout: 1_000 };
const SANDBOX = `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * A control plane whose first ListDevices page never contains any device and
 * only offers a continuation token, so a name read from that page cannot
 * resolve. `failGet` makes GetDevice fail with `unavailable`.
 */
function transportWith(failGet: boolean): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "ListDevices") {
        const response = await mock.unary(method, ...rest);
        return {
          ...response,
          message: {
            ...response.message,
            devices: [],
            nextPageToken: "next-page",
          },
        } as typeof response;
      }
      if (method.name === "GetDevice" && failGet) {
        throw new ConnectError("device unavailable", Code.Unavailable);
      }
      return mock.unary(method, ...rest);
    },
  };
}

describe("sandbox detail device name", () => {
  test(
    "shows the device name when the device is not on the first list page",
    async () => {
      renderConsole(SANDBOX, { transport: transportWith(false) });
      const link = await screen.findByRole(
        "link",
        { name: "build-box-1" },
        WAIT,
      );
      expect(link.getAttribute("href")).toContain(
        `/devices/${MOCK_IDS.buildBox}`,
      );
    },
    // Setup allowance plus the longest wait: the runner must outlast the
    // Testing Library lookup so a missing link reports the lookup failure.
    TEST_SETUP_MS + WAIT.timeout,
  );

  test(
    "keeps the device id as the link label when the name is unavailable",
    async () => {
      renderConsole(SANDBOX, { transport: transportWith(true) });
      const link = await screen.findByRole(
        "link",
        { name: MOCK_IDS.buildBox },
        WAIT,
      );
      await waitFor(
        () =>
          expect(link.getAttribute("href")).toContain(
            `/devices/${MOCK_IDS.buildBox}`,
          ),
        HREF_WAIT,
      );
      expect(screen.queryByRole("link", { name: "build-box-1" })).toBeNull();
    },
    // Setup allowance plus both sequential waits (lookup, then href).
    TEST_SETUP_MS + WAIT.timeout + HREF_WAIT.timeout,
  );
});
