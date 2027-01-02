// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { createMockTransport } from "./mock-api.ts";

function mockSetting(key: string): string | null {
  try {
    return window.sessionStorage.getItem(key);
  } catch {
    return null;
  }
}

/**
 * The response delay of the mock API, so the end-to-end suite can show the
 * loading states. Only mock builds read it.
 */
function mockResponseDelayMs(): number {
  const value = Number(mockSetting("sandcrew.mock-response-delay-ms"));
  return Number.isFinite(value) && value > 0 ? value : 0;
}

export function browserTransport() {
  return createMockTransport({
    chatActionFixture: () => mockSetting("sandcrew.mock-chat-action"),
    sessionRefreshFixture: () => mockSetting("sandcrew.mock-session-refresh"),
    pausedRetentionExpiredSession: () =>
      mockSetting("sandcrew.mock-paused-retention-expired-session") === "true",
    pausedEmptySession: () =>
      mockSetting("sandcrew.mock-paused-empty-session") === "true",
    failSendMessage: () => {
      switch (mockSetting("sandcrew.mock-send-message-error")) {
        case "failed_precondition":
          return Code.FailedPrecondition;
      }
    },
    emptyMineSessions: () =>
      mockSetting("sandcrew.mock-empty-mine-sessions") === "true",
    responseDelayMs: mockResponseDelayMs(),
    singleRowListPages:
      mockSetting("sandcrew.mock-single-row-list-pages") === "true",
    vapidPublicKey: () => mockSetting("sandcrew.mock-vapid-public-key"),
    dropSendMessageResponse: () =>
      mockSetting("sandcrew.mock-drop-send-response") === "true",
    failOrganizations: () => {
      switch (mockSetting("sandcrew.mock-organizations-error")) {
        case "unavailable":
          return Code.Unavailable;
        case "unauthenticated":
          return Code.Unauthenticated;
      }
    },
    repeatOrganizationsToken: () =>
      mockSetting("sandcrew.mock-repeat-organizations-token") === "true",
    failWatchSessions: () => {
      switch (mockSetting("sandcrew.mock-watch-sessions-error")) {
        case "not_found":
          return Code.NotFound;
        case "unavailable":
          return Code.Unavailable;
        case "permission_denied":
          return Code.PermissionDenied;
      }
    },
    failAgentOptions: () =>
      mockSetting("sandcrew.mock-agent-options-fail") === "true",
    removedAgentMode: () => mockSetting("sandcrew.mock-removed-agent-mode"),
    agentModelOptionName: () =>
      mockSetting("sandcrew.mock-agent-model-option-name"),
    longModeIdentifier: () => mockSetting("sandcrew.mock-long-mode-id"),
    longModeName: () => mockSetting("sandcrew.mock-long-mode-name"),
    longPermissionOption: () =>
      mockSetting("sandcrew.mock-long-permission-option"),
    disallowedRunnerProfile: () =>
      mockSetting("sandcrew.mock-disallowed-runner-profile"),
    adminAllowedRunnerProfile: () =>
      mockSetting("sandcrew.mock-admin-allowed-runner-profile"),
    removedSessionSecret: () =>
      mockSetting("sandcrew.mock-removed-session-secret"),
    runnerProfileName: () => mockSetting("sandcrew.mock-runner-profile-name"),
    manyToolCalls: () =>
      mockSetting("sandcrew.mock-many-tool-calls") === "true",
    longTranscript: () =>
      mockSetting("sandcrew.mock-long-transcript") === "true",
    numberedLists: () => mockSetting("sandcrew.mock-numbered-lists") === "true",
    inlineLinks: () => mockSetting("sandcrew.mock-inline-links") === "true",
    spacedPaths: () => mockSetting("sandcrew.mock-spaced-paths") === "true",
    longToolOutput: () =>
      mockSetting("sandcrew.mock-long-tool-output") === "true",
  });
}
