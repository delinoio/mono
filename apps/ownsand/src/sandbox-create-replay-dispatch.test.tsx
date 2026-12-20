// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import type { Transport } from "@connectrpc/connect";
import { createApiTransport } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const ORIGIN = "https://api.test";
const SANDBOXES = `/orgs/${MOCK_IDS.acme}/sandboxes`;
const RESERVATION_MS = 24 * 60 * 60 * 1000;
const originalFetch = globalThis.fetch;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  globalThis.fetch = originalFetch;
});

/**
 * A transport that sends CreateSandbox through the real API transport, with a
 * fetch stub that loses every reply and a token source that the test holds
 * from the second request on. Other methods use the mock.
 */
function createViaApiTransport() {
  const sent: { headers: Headers; body: string }[] = [];
  globalThis.fetch = (async (_url: unknown, init?: RequestInit) => {
    sent.push({
      headers: new Headers(init?.headers),
      body: Array.from(init?.body as Uint8Array).join(","),
    });
    throw new TypeError("network lost");
  }) as typeof fetch;
  let tokenRequests = 0;
  let releaseToken: (() => void) | undefined;
  let holdToken = false;
  const api = createApiTransport(ORIGIN, async () => {
    tokenRequests += 1;
    if (holdToken) {
      await new Promise<void>((resolve) => {
        releaseToken = resolve;
      });
    }
    return "token";
  });
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name !== "CreateSandbox") return mock.unary(method, ...rest);
      return api.unary(method, ...rest);
    },
  };
  return {
    transport,
    sent,
    holdNextToken: () => {
      holdToken = true;
    },
    releaseToken: async () => {
      await act(async () => {
        releaseToken?.();
      });
    },
    tokenRequests: () => tokenRequests,
  };
}

async function openAndCreate(transport: Transport) {
  renderConsole(SANDBOXES, { transport });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
  });
  const dialog = within(
    await screen.findByRole("dialog", { name: "Create a sandbox" }),
  );
  await act(async () => {
    fireEvent.click(dialog.getByRole("button", { name: "Create" }));
  });
  expect(
    await dialog.findByText(/The sandbox may have been created/),
  ).toBeTruthy();
  return dialog;
}

describe("sandbox create replay dispatch deadline", () => {
  test("sends no replay when preparing it outlasts the reservation", async () => {
    const start = Date.now();
    const now = rs.spyOn(Date, "now").mockReturnValue(start);
    try {
      const api = createViaApiTransport();
      const dialog = await openAndCreate(api.transport);
      expect(api.sent).toHaveLength(1);

      // The replay starts inside the window; its token is slow to arrive.
      now.mockReturnValue(start + RESERVATION_MS - 1);
      api.holdNextToken();
      await act(async () => {
        fireEvent.click(
          dialog.getByRole("button", { name: "Retry original request" }),
        );
      });
      expect(api.tokenRequests()).toBe(2);
      now.mockReturnValue(start + RESERVATION_MS + 1);
      await api.releaseToken();
      await act(async () => {});

      expect(api.sent).toHaveLength(1);
      expect(dialog.getByText(/Check the sandbox list/)).toBeTruthy();
      expect(
        dialog.getByRole<HTMLButtonElement>("button", {
          name: "Retry original request",
        }).disabled,
      ).toBe(true);
      expect(window.location.pathname).toBe(SANDBOXES);
    } finally {
      now.mockRestore();
    }
  });

  test("sends the original request and key when the token arrives in time", async () => {
    const start = Date.now();
    const now = rs.spyOn(Date, "now").mockReturnValue(start);
    try {
      const api = createViaApiTransport();
      const dialog = await openAndCreate(api.transport);

      now.mockReturnValue(start + RESERVATION_MS - 1);
      api.holdNextToken();
      await act(async () => {
        fireEvent.click(
          dialog.getByRole("button", { name: "Retry original request" }),
        );
      });
      await api.releaseToken();
      await act(async () => {});

      expect(api.sent).toHaveLength(2);
      expect(api.sent[1]?.headers.get("authorization")).toBe("Bearer token");
      // The replay carries the same request message, including its key.
      expect(api.sent[0]?.body.length).toBeGreaterThan(0);
      expect(api.sent[1]?.body).toBe(api.sent[0]?.body);
    } finally {
      now.mockRestore();
    }
  });
});
