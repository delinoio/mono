// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { act, screen, waitFor, within } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  ACME,
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  holdResponse,
  renderConsole,
  settle,
} from "./console-test-support.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { COARSE_OR_COMPACT_QUERY, COMPACT_VIEWPORT_QUERY } from "./viewport.ts";

const FAILED_RESUME =
  "The session cannot be resumed right now. Try again in a moment. (failed_precondition)";
const PAUSED_CHAT_PATH = `/orgs/${ACME}/sessions/${MOCK_IDS.pausedSession}`;
const originalMatchMedia = window.matchMedia;

beforeEach(beforeEachConsoleTest);
afterEach(async () => {
  window.matchMedia = originalMatchMedia;
  await afterEachConsoleTest();
});

function stubCompactViewport() {
  window.matchMedia = ((query: string) =>
    ({
      matches:
        query === COMPACT_VIEWPORT_QUERY || query === COARSE_OR_COMPACT_QUERY,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }) as MediaQueryList) as typeof window.matchMedia;
}

/** Fails ResumeSession with failed_precondition, optionally after `wait`. */
function failingResume(base: Transport, wait?: Promise<void>): Transport {
  return {
    ...base,
    async unary(method, ...args) {
      if (method.name === SessionService.method.resumeSession.name) {
        await wait;
        throw new ConnectError(
          "The session cannot be resumed right now. Try again in a moment.",
          Code.FailedPrecondition,
        );
      }
      return base.unary(method, ...args);
    },
  };
}

async function startFailedResume(transport: Transport) {
  renderConsole(PAUSED_CHAT_PATH, { transport });
  const banner = await screen.findByRole("status", { name: "Session state" });
  await click(within(banner).getByRole("button", { name: "Resume again" }));
}

async function leaveToSessionList() {
  await click(screen.getByRole("link", { name: "Back to the sessions" }));
  expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
  const list = await screen.findByRole("list", { name: "Sessions" });
  expect(within(list).getByText("Upgrade the build tools")).toBeTruthy();
}

async function browserBackToChat() {
  await act(async () => {
    window.history.back();
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(window.location.pathname).toBe(PAUSED_CHAT_PATH);
  await screen.findByRole("button", { name: "Resume again" });
  await settle();
}

describe("failed chat action toast belongs to its chat visit", () => {
  test("dismisses the resume toast when leaving and keeps it hidden after returning", async () => {
    stubCompactViewport();
    await startFailedResume(
      failingResume(createMockTransport({ agentStepMs: 5 })),
    );
    expect(await screen.findByText(FAILED_RESUME)).toBeTruthy();

    await leaveToSessionList();
    expect(toast.toasts().map((item) => item.title)).not.toContain(
      FAILED_RESUME,
    );
    await waitFor(() => expect(screen.queryByText(FAILED_RESUME)).toBeNull(), {
      timeout: 2_000,
    });
    await browserBackToChat();
    expect(toast.toasts().map((item) => item.title)).not.toContain(
      FAILED_RESUME,
    );
    expect(screen.queryByText(FAILED_RESUME)).toBeNull();
  });

  test("shows no resume toast when the failure arrives on the session list", async () => {
    stubCompactViewport();
    const held = holdResponse();
    await startFailedResume(
      failingResume(createMockTransport({ agentStepMs: 5 }), held.promise),
    );

    await leaveToSessionList();
    await act(async () => {
      held.resolve();
    });
    await settle();
    expect(toast.toasts().map((item) => item.title)).not.toContain(
      FAILED_RESUME,
    );
    expect(screen.queryByText(FAILED_RESUME)).toBeNull();
    await browserBackToChat();
    expect(toast.toasts().map((item) => item.title)).not.toContain(
      FAILED_RESUME,
    );
    expect(screen.queryByText(FAILED_RESUME)).toBeNull();
  });
});
