// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

async function renderSandbox(
  sandboxId: string,
  transport = createMockTransport(),
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes/${sandboxId}`, {
    transport,
    queryClient,
  });
}

/** A control plane where PauseSandbox stores the pause but returns `unavailable`. */
function pauseFinishesLater(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      if (method.name !== "PauseSandbox") {
        return mock.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      }
      await mock.unary(method, signal, timeout, header, input, contextValues);
      throw new ConnectError("no agent confirmation", Code.Unavailable);
    },
  };
}

describe("sandbox state action focus", () => {
  test(
    "moves focus to Resume when a successful Pause removes the focused button",
    async () => {
      await renderSandbox(MOCK_IDS.runningSandbox);
      const pause = await screen.findByRole("button", { name: "Pause" }, WAIT);
      act(() => pause.focus());
      fireEvent.click(pause);

      const resume = await screen.findByRole(
        "button",
        { name: "Resume" },
        WAIT,
      );
      await waitFor(() => expect(document.activeElement).toBe(resume), WAIT);
    },
    TEST_SETUP_MS + 2 * WAIT.timeout,
  );

  test(
    "moves focus to Resume after a Pause that finishes during the readback",
    async () => {
      await renderSandbox(MOCK_IDS.runningSandbox, pauseFinishesLater());
      const pause = await screen.findByRole("button", { name: "Pause" }, WAIT);
      act(() => pause.focus());
      fireEvent.click(pause);

      const resume = await screen.findByRole(
        "button",
        { name: "Resume" },
        WAIT,
      );
      await waitFor(() => expect(document.activeElement).toBe(resume), WAIT);
    },
    TEST_SETUP_MS + 2 * WAIT.timeout,
  );

  test(
    "moves focus to Pause when a successful Resume removes the focused button",
    async () => {
      await renderSandbox(MOCK_IDS.pausedSandbox);
      const resume = await screen.findByRole(
        "button",
        { name: "Resume" },
        WAIT,
      );
      act(() => resume.focus());
      fireEvent.click(resume);

      const pause = await screen.findByRole("button", { name: "Pause" }, WAIT);
      await waitFor(() => expect(document.activeElement).toBe(pause), WAIT);
    },
    TEST_SETUP_MS + 2 * WAIT.timeout,
  );

  test(
    "keeps a focus that the user moved elsewhere",
    async () => {
      await renderSandbox(MOCK_IDS.runningSandbox);
      const pause = await screen.findByRole("button", { name: "Pause" }, WAIT);
      const copy = screen.getByRole("button", { name: "Copy ID" });
      act(() => pause.focus());
      fireEvent.click(pause);
      act(() => copy.focus());

      await screen.findByRole("button", { name: "Resume" }, WAIT);
      await settle(100);
      expect(document.activeElement).toBe(copy);
    },
    TEST_SETUP_MS + 2 * WAIT.timeout,
  );
});
