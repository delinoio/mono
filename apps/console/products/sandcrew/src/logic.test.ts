// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { durationFromMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  AgentActivity,
  BridgeErrorKind,
  PermissionOptionKind,
  PermissionOutcome,
  StopReason,
  ToolCallStatus,
  ToolKind,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import { PermissionMode } from "@delino/sandcrew-protos/v1/common_pb";
import { CredentialService } from "@delino/sandcrew-protos/v1/credential_pb";
import { OrganizationSettingsSchema } from "@delino/sandcrew-protos/v1/organization_pb";
import {
  type ListSessionsResponse,
  ListSessionsResponseSchema,
  SessionSchema,
  type TranscriptEvent,
  TranscriptEventSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import type { InfiniteData } from "@tanstack/react-query";
import { beforeEach, describe, expect, test } from "@rstest/core";
import {
  authJsonError,
  MAX_AUTH_JSON_BYTES,
} from "./components/credentials.tsx";
import { canManageOrganization, visibleSections } from "./components/shell.tsx";
import {
  AuthMode,
  DEFAULT_API_ORIGIN,
  readConsoleConfig,
  REQUIRED_API_SCOPE,
} from "./config.ts";
import { pluginConsoleConfig } from "./config-plugin.ts";
import { errorCodeLabel, errorMessageWithCode } from "./format.ts";
import { diffLines, DiffLineKind, MAX_DIFF_CELLS } from "./diff.ts";
import { safeHref } from "./markdown.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { updateSessionPages } from "./pages/session-list.tsx";
import {
  draftFromSettings,
  mergeDraft,
  settingsUpdate,
  validateDraft,
} from "./pages/settings-organization.tsx";
import { parseRoute, RouteId, routePath } from "./router.tsx";
import { secretNameError } from "./session-secret.ts";
import {
  readSelectedOrganization,
  readSessionFilter,
  SessionFilter,
  writeSelectedOrganization,
  writeSessionFilter,
} from "./storage.ts";
import { isTerminalStreamError, reconnectDelayMs } from "./streams.ts";
import {
  buildTranscript,
  ChatItemKind,
  isTurnRunning,
  mergeEvents,
} from "./transcript.ts";
import {
  base64UrlToBytes,
  browserLabel,
  browserPushEnvironment,
  bytesToBase64Url,
  type PushEnvironment,
  PushOptInError,
  PushOptInFailure,
  PushSupport,
  pushSupport,
  subscribeToPush,
  subscribeToPushSupport,
} from "./web-push.ts";
import { Role } from "@delino/sandcrew-protos/v1/common_pb";

type EventInit = MessageInitShape<typeof TranscriptEventSchema>["event"];

function events(...cases: EventInit[]): TranscriptEvent[] {
  return cases.map((event, index) =>
    create(TranscriptEventSchema, { sequence: BigInt(index + 1), event }),
  );
}

const text = (value: string) => ({
  content: { block: { case: "text" as const, value } },
});

describe("configuration", () => {
  test("requires the sandcrew:use scope and the SandCrew API origin", () => {
    const config = readConsoleConfig(
      {
        PUBLIC_LOGTO_ENDPOINT: "\u00a0https://auth.example.com\u00a0",
        PUBLIC_LOGTO_APP_ID: "app",
        PUBLIC_LOGTO_SCOPES: "openid sandcrew:use",
      },
      { production: true },
    );
    expect(config.apiOrigin).toBe("https://sandcrew.api.delino.io");
    expect(config.logto?.endpoint).toBe("https://auth.example.com");
    expect(config.logto?.scopes).toEqual([REQUIRED_API_SCOPE, "openid"]);
    expect(REQUIRED_API_SCOPE).toBe("sandcrew:use");
  });

  test("rejects the mock API in a production build", () => {
    expect(() =>
      readConsoleConfig(
        { PUBLIC_SANDCREW_MOCK_API: "true" },
        { production: true },
      ),
    ).toThrow("PUBLIC_SANDCREW_MOCK_API must not be set");
    expect(
      readConsoleConfig(
        { PUBLIC_SANDCREW_MOCK_API: " true " },
        { production: false },
      ).authMode,
    ).toBe(AuthMode.Mock);
  });

  test.each([
    ["ASCII", " \tHTTPS://API.EXAMPLE.COM:443/\n "],
    ["Unicode", "\u00a0HTTPS://API.EXAMPLE.COM:443/\u00a0"],
  ])("trims %s whitespace before normalizing the API origin", (_, value) => {
    expect(
      readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production: true })
        .apiOrigin,
    ).toBe("https://api.example.com");
  });

  test.each([
    ["empty", ""],
    ["ASCII whitespace", " \t\r\n"],
    ["Unicode whitespace", "\u00a0\u2003"],
  ])("uses the default API origin for %s", (_, value) => {
    expect(
      readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production: true })
        .apiOrigin,
    ).toBe(DEFAULT_API_ORIGIN);
  });

  test.each([
    ["ftp://api.example.com", "must use http or https"],
    ["https://api.example.com/v1", "must be an origin"],
    ["https://api.example.com/.", "must be an origin"],
    ["https://api.example.com?", "must be an origin"],
    ["https://api.example.com#", "must be an origin"],
    ["https://api.example.com\\", "must be an origin"],
    ["https:///api.example.com", "must be an origin"],
    ["https://user:pass@api.example.com", "must not contain credentials"],
    ["https://@api.example.com", "must use an authority without"],
    ["https://api.\texample.com", "must use an authority without"],
    ["https://api.\nexample.com", "must use an authority without"],
  ])("rejects a padded API origin written as %j", (value, error) => {
    expect(() =>
      readConsoleConfig(
        { PUBLIC_API_ORIGIN: `\u00a0${value}\u00a0` },
        { production: true },
      ),
    ).toThrow(`PUBLIC_API_ORIGIN ${error}`);
  });

  const emptyPorts = [
    "https://example.invalid:",
    "https://example.invalid:/",
    "https://[::1]:/",
  ];

  test.each(emptyPorts)("rejects an empty API origin port in %j", (value) => {
    for (const production of [true, false]) {
      expect(() =>
        readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production }),
      ).toThrow(/^PUBLIC_API_ORIGIN must specify a port after the colon$/);
    }
    // The API check also runs in mock mode.
    expect(() =>
      readConsoleConfig(
        { PUBLIC_API_ORIGIN: value, PUBLIC_SANDCREW_MOCK_API: "true" },
        { production: false },
      ),
    ).toThrow(/^PUBLIC_API_ORIGIN must specify a port after the colon$/);
  });

  test.each(emptyPorts)(
    "rejects an empty Logto endpoint port in %j with and without an app ID",
    (value) => {
      for (const production of [true, false]) {
        for (const appId of [{ PUBLIC_LOGTO_APP_ID: "app" }, {}]) {
          expect(() =>
            readConsoleConfig(
              { PUBLIC_LOGTO_ENDPOINT: value, ...appId },
              { production },
            ),
          ).toThrow(
            /^PUBLIC_LOGTO_ENDPOINT must specify a port after the colon$/,
          );
        }
      }
    },
  );

  test("skips the Logto endpoint in development mock mode", () => {
    const config = readConsoleConfig(
      {
        PUBLIC_LOGTO_ENDPOINT: "https://example.invalid:",
        PUBLIC_SANDCREW_MOCK_API: "true",
      },
      { production: false },
    );
    expect(config.authMode).toBe(AuthMode.Mock);
    expect(config.logto).toBeUndefined();
  });

  test.each([
    ["https://example.invalid/", "https://example.invalid"],
    ["https://example.invalid:8443/", "https://example.invalid:8443"],
    ["https://example.invalid:443/", "https://example.invalid"],
    ["https://[::1]/", "https://[::1]"],
    ["http://[::1]:8080/", "http://[::1]:8080"],
  ])("accepts the origin %j as %j", (value, origin) => {
    expect(
      readConsoleConfig({ PUBLIC_API_ORIGIN: value }, { production: true })
        .apiOrigin,
    ).toBe(origin);
    expect(
      readConsoleConfig(
        { PUBLIC_LOGTO_ENDPOINT: value, PUBLIC_LOGTO_APP_ID: "app" },
        { production: true },
      ).logto?.endpoint,
    ).toBe(origin);
  });

  test.each([["PUBLIC_API_ORIGIN"], ["PUBLIC_LOGTO_ENDPOINT"]] as const)(
    "fails the Rsbuild validation for an empty %s port",
    (name) => {
      for (const mode of ["production", "development"]) {
        const callbacks: Array<(config: unknown) => void> = [];
        pluginConsoleConfig({ [name]: "https://[::1]:/" }).setup({
          context: { action: "build" },
          modifyEnvironmentConfig: (callback: (config: unknown) => void) => {
            callbacks.push(callback);
          },
        } as never);
        expect(() => callbacks[0]({ mode, source: { define: {} } })).toThrow(
          `${name} must specify a port after the colon`,
        );
      }
    },
  );

  test("passes the Rsbuild validation for a valid origin", () => {
    const callbacks: Array<(config: unknown) => void> = [];
    pluginConsoleConfig({
      PUBLIC_API_ORIGIN: "https://example.invalid:8443/",
    }).setup({
      context: { action: "build" },
      modifyEnvironmentConfig: (callback: (config: unknown) => void) => {
        callbacks.push(callback);
      },
    } as never);
    const config = { mode: "production", source: { define: {} } };
    expect(() => callbacks[0](config)).not.toThrow();
  });
});

describe("router", () => {
  const org = "0194c000-0000-7000-8000-000000000001";
  test.each([
    ["/", { id: RouteId.OrganizationPick }],
    ["/callback", { id: RouteId.SignInCallback }],
    [`/orgs/${org}/sessions`, { id: RouteId.SessionList, organizationId: org }],
    [
      `/orgs/${org}/sessions/new`,
      { id: RouteId.SessionNew, organizationId: org },
    ],
    [
      `/orgs/${org}/sessions/abc`,
      { id: RouteId.SessionChat, organizationId: org, sessionId: "abc" },
    ],
    [
      `/orgs/${org}/settings`,
      { id: RouteId.SettingsUser, organizationId: org },
    ],
    [
      `/orgs/${org}/settings/organization`,
      { id: RouteId.SettingsOrg, organizationId: org },
    ],
    [`/orgs/${org}`, { id: RouteId.NotFound }],
    [`/orgs/${org}/settings/other`, { id: RouteId.NotFound }],
    [`/orgs/${org}/sessions/a/b`, { id: RouteId.NotFound }],
    ["/orgs/%E0%A4%A", { id: RouteId.NotFound }],
  ])("parses %s", (path, route) => {
    expect(parseRoute(path)).toEqual(route);
  });

  test("builds every organization route back to its path", () => {
    for (const path of [
      `/orgs/${org}/sessions`,
      `/orgs/${org}/sessions/new`,
      `/orgs/${org}/sessions/s1`,
      `/orgs/${org}/settings`,
      `/orgs/${org}/settings/organization`,
    ]) {
      expect(routePath(parseRoute(path))).toBe(path);
    }
  });

  test("shows the organization settings only to owners and admins", () => {
    expect(canManageOrganization(Role.OWNER)).toBe(true);
    expect(canManageOrganization(Role.ADMIN)).toBe(true);
    expect(canManageOrganization(Role.MEMBER)).toBe(false);
    expect(visibleSections(Role.MEMBER).map((s) => s.id)).not.toContain(
      RouteId.SettingsOrg,
    );
    expect(visibleSections(Role.ADMIN).map((s) => s.id)).toContain(
      RouteId.SettingsOrg,
    );
  });
});

describe("transcript", () => {
  test("joins consecutive chunks of the same kind into one item", () => {
    const t = buildTranscript(
      events(
        { case: "userMessageChunk", value: text("Hello ") },
        { case: "userMessageChunk", value: text("agent") },
        { case: "agentThoughtChunk", value: text("thinking") },
        { case: "agentMessageChunk", value: text("Hi") },
        { case: "agentMessageChunk", value: text("!") },
      ),
    );
    expect(t.items.map((i) => i.kind)).toEqual([
      ChatItemKind.UserMessage,
      ChatItemKind.AgentThought,
      ChatItemKind.AgentMessage,
    ]);
    const first = t.items[0]!;
    expect(first.kind === ChatItemKind.UserMessage && first.blocks).toEqual([
      expect.objectContaining({
        block: { case: "text", value: "Hello agent" },
      }),
    ]);
  });

  test("applies tool call updates in place", () => {
    const t = buildTranscript(
      events(
        {
          case: "toolCall",
          value: {
            toolCallId: "t1",
            title: "Run tests",
            kind: ToolKind.EXECUTE,
            status: ToolCallStatus.PENDING,
            rawInput: "{}",
          },
        },
        { case: "agentMessageChunk", value: text("Running") },
        {
          case: "toolCallUpdate",
          value: {
            toolCallId: "t1",
            status: ToolCallStatus.COMPLETED,
            rawOutput: '{"ok":true}',
            content: {
              items: [
                {
                  content: { case: "terminal", value: { terminalId: "term" } },
                },
              ],
            },
          },
        },
      ),
    );
    expect(t.items).toHaveLength(2);
    expect(t.items[0]).toMatchObject({
      kind: ChatItemKind.ToolCall,
      title: "Run tests",
      status: ToolCallStatus.COMPLETED,
      rawInput: "{}",
      rawOutput: '{"ok":true}',
    });
  });

  test.each([
    [undefined, "full output", undefined, "full output"],
    ["earlier output", "full output", undefined, "full output"],
    ["earlier output", undefined, undefined, "earlier output"],
    ["earlier output", "full output", "later output", "later output"],
    ["earlier output", "full output", "", ""],
  ])(
    "merges earlier (%s), full (%s), and later (%s) tool output",
    (earlier, full, later, expected) => {
      const updates: EventInit[] = [];
      if (earlier !== undefined) {
        updates.push({
          case: "toolCallUpdate",
          value: { toolCallId: "t1", rawOutput: earlier },
        });
      }
      updates.push({
        case: "toolCall",
        value: { toolCallId: "t1", title: "Run tests", rawOutput: full },
      });
      if (later !== undefined) {
        updates.push({
          case: "toolCallUpdate",
          value: { toolCallId: "t1", rawOutput: later },
        });
      }

      expect(buildTranscript(events(...updates)).items).toEqual([
        expect.objectContaining({
          kind: ChatItemKind.ToolCall,
          title: "Run tests",
          rawOutput: expected,
        }),
      ]);
    },
  );

  test("keeps only the latest plan", () => {
    const t = buildTranscript(
      events(
        { case: "plan", value: { entries: [{ content: "one" }] } },
        { case: "agentMessageChunk", value: text("x") },
        { case: "plan", value: { entries: [{ content: "two" }] } },
      ),
    );
    expect(t.items.filter((i) => i.kind === ChatItemKind.Plan)).toEqual([
      expect.objectContaining({
        entries: [expect.objectContaining({ content: "two" })],
      }),
    ]);
    expect(t.items.at(-1)?.kind).toBe(ChatItemKind.Plan);
  });

  test("removes the plan when an empty plan clears it", () => {
    const t = buildTranscript(
      events(
        { case: "agentMessageChunk", value: text("before") },
        { case: "plan", value: { entries: [{ content: "one" }] } },
        { case: "plan", value: { entries: [] } },
      ),
    );
    expect(t.items.some((i) => i.kind === ChatItemKind.Plan)).toBe(false);
    expect(t.items).toHaveLength(1);
  });

  test("shows a new plan after an empty plan cleared the previous one", () => {
    const t = buildTranscript(
      events(
        { case: "plan", value: { entries: [{ content: "one" }] } },
        { case: "plan", value: { entries: [] } },
        { case: "plan", value: { entries: [{ content: "two" }] } },
      ),
    );
    expect(t.items.filter((i) => i.kind === ChatItemKind.Plan)).toEqual([
      expect.objectContaining({
        entries: [expect.objectContaining({ content: "two" })],
      }),
    ]);
  });

  test("an empty plan without a previous plan inserts no item", () => {
    const t = buildTranscript(
      events(
        { case: "agentMessageChunk", value: text("x") },
        { case: "plan", value: { entries: [] } },
      ),
    );
    expect(t.items.some((i) => i.kind === ChatItemKind.Plan)).toBe(false);
    expect(t.items).toHaveLength(1);
  });

  test("tracks pending permission requests and auto-approved answers", () => {
    const t = buildTranscript(
      events(
        {
          case: "toolCall",
          value: { toolCallId: "t1", title: "rm -rf build" },
        },
        {
          case: "permissionRequest",
          value: {
            permissionRequestId: "p1",
            toolCallId: "t1",
            options: [
              {
                optionId: "a",
                name: "Allow",
                kind: PermissionOptionKind.ALLOW_ONCE,
              },
            ],
          },
        },
        {
          case: "permissionResponse",
          value: {
            permissionRequestId: "p1",
            outcome: PermissionOutcome.SELECTED,
            optionId: "a",
            autoApproved: true,
          },
        },
        {
          case: "permissionRequest",
          value: { permissionRequestId: "p2", toolCallId: "t1" },
        },
        {
          case: "sessionState",
          value: { state: AgentActivity.WAITING_FOR_PERMISSION },
        },
      ),
    );
    expect(t.pendingPermissionIds).toEqual(["p2"]);
    expect(t.items[1]).toMatchObject({
      kind: ChatItemKind.Permission,
      toolTitle: "rm -rf build",
      response: expect.objectContaining({ autoApproved: true }),
    });
    expect(isTurnRunning(t)).toBe(true);
  });

  test("updates a permission prompt title when its tool call title changes", () => {
    const t = buildTranscript(
      events(
        { case: "toolCall", value: { toolCallId: "t1", title: "Draft" } },
        {
          case: "permissionRequest",
          value: { permissionRequestId: "p1", toolCallId: "t1" },
        },
        {
          case: "toolCallUpdate",
          value: { toolCallId: "t1", title: "Confirmed title" },
        },
      ),
    );
    expect(t.items[0]).toMatchObject({
      kind: ChatItemKind.ToolCall,
      title: "Confirmed title",
    });
    expect(t.items[1]).toMatchObject({
      kind: ChatItemKind.Permission,
      toolTitle: "Confirmed title",
    });
  });

  test("gives permission prompts the title of a tool call that arrives later", () => {
    const t = buildTranscript(
      events(
        {
          case: "permissionRequest",
          value: { permissionRequestId: "p1", toolCallId: "t1" },
        },
        {
          case: "permissionResponse",
          value: {
            permissionRequestId: "p1",
            outcome: PermissionOutcome.SELECTED,
            optionId: "a",
          },
        },
        { case: "toolCall", value: { toolCallId: "t1", title: "Draft" } },
        {
          case: "toolCallUpdate",
          value: { toolCallId: "t1", title: "Confirmed title" },
        },
      ),
    );
    expect(t.items).toHaveLength(2);
    expect(t.items[0]).toMatchObject({
      kind: ChatItemKind.Permission,
      toolTitle: "Confirmed title",
      response: expect.objectContaining({ optionId: "a" }),
    });
    expect(t.items[1]).toMatchObject({
      kind: ChatItemKind.ToolCall,
      title: "Confirmed title",
    });
  });

  test("keeps a previous bridge permission title when a tool call ID is reused", () => {
    const t = buildTranscript(
      events(
        { case: "toolCall", value: { toolCallId: "t1", title: "Read file" } },
        {
          case: "permissionRequest",
          value: { permissionRequestId: "p1", toolCallId: "t1" },
        },
        { case: "hello", value: {} },
        {
          case: "toolCall",
          value: { toolCallId: "t1", title: "Delete file" },
        },
        {
          case: "toolCallUpdate",
          value: { toolCallId: "t1", title: "Delete file confirmed" },
        },
      ),
    );
    expect(t.items).toHaveLength(3);
    expect(t.items[0]).toMatchObject({
      kind: ChatItemKind.ToolCall,
      title: "Read file",
    });
    expect(t.items[1]).toMatchObject({
      kind: ChatItemKind.Permission,
      permissionRequestId: "p1",
      toolTitle: "Read file",
      response: expect.objectContaining({
        outcome: PermissionOutcome.CANCELLED,
      }),
    });
    expect(t.items[2]).toMatchObject({
      kind: ChatItemKind.ToolCall,
      title: "Delete file confirmed",
    });
  });

  test("follows a tool call title only for permission requests of the current bridge", () => {
    const t = buildTranscript(
      events(
        { case: "toolCall", value: { toolCallId: "t1", title: "Read file" } },
        {
          case: "permissionRequest",
          value: { permissionRequestId: "p1", toolCallId: "t1" },
        },
        {
          case: "permissionResponse",
          value: {
            permissionRequestId: "p1",
            outcome: PermissionOutcome.SELECTED,
            optionId: "a",
          },
        },
        { case: "hello", value: {} },
        {
          case: "permissionRequest",
          value: { permissionRequestId: "p2", toolCallId: "t1" },
        },
        {
          case: "toolCall",
          value: { toolCallId: "t1", title: "Delete file" },
        },
        {
          case: "toolCallUpdate",
          value: { toolCallId: "t1", title: "Delete file confirmed" },
        },
      ),
    );
    expect(t.items).toHaveLength(4);
    expect(t.items[1]).toMatchObject({
      kind: ChatItemKind.Permission,
      permissionRequestId: "p1",
      toolTitle: "Read file",
      response: expect.objectContaining({ optionId: "a" }),
    });
    expect(t.items[2]).toMatchObject({
      kind: ChatItemKind.Permission,
      permissionRequestId: "p2",
      toolTitle: "Delete file confirmed",
    });
    expect(t.items[3]).toMatchObject({
      kind: ChatItemKind.ToolCall,
      title: "Delete file confirmed",
    });
  });

  test("keeps the tool calls of a previous bridge when an ID is reused", () => {
    const t = buildTranscript(
      events(
        {
          case: "toolCall",
          value: {
            toolCallId: "t1",
            title: "Read file",
            kind: ToolKind.READ,
            status: ToolCallStatus.COMPLETED,
            rawOutput: "old output",
          },
        },
        {
          case: "turnEnded",
          value: { stopReason: StopReason.END_TURN },
        },
        { case: "hello", value: {} },
        {
          case: "toolCall",
          value: {
            toolCallId: "t1",
            title: "Next file",
            kind: ToolKind.READ,
            status: ToolCallStatus.PENDING,
          },
        },
        {
          case: "toolCallUpdate",
          value: { toolCallId: "t1", status: ToolCallStatus.IN_PROGRESS },
        },
      ),
    );
    expect(t.items.map((i) => i.kind)).toEqual([
      ChatItemKind.ToolCall,
      ChatItemKind.TurnEnded,
      ChatItemKind.ToolCall,
    ]);
    expect(t.items[0]).toMatchObject({
      title: "Read file",
      status: ToolCallStatus.COMPLETED,
      rawOutput: "old output",
    });
    expect(t.items[2]).toMatchObject({
      title: "Next file",
      status: ToolCallStatus.IN_PROGRESS,
      rawOutput: "",
    });
  });

  test("closes the permission requests of a previous bridge at hello", () => {
    const t = buildTranscript(
      events(
        {
          case: "permissionRequest",
          value: { permissionRequestId: "p1", toolCallId: "t1" },
        },
        {
          case: "permissionRequest",
          value: { permissionRequestId: "p2", toolCallId: "t2" },
        },
        {
          case: "permissionResponse",
          value: {
            permissionRequestId: "p2",
            outcome: PermissionOutcome.SELECTED,
            optionId: "a",
          },
        },
        { case: "hello", value: {} },
        {
          case: "permissionRequest",
          value: { permissionRequestId: "p3", toolCallId: "t3" },
        },
      ),
    );
    expect(t.pendingPermissionIds).toEqual(["p3"]);
    expect(t.items).toHaveLength(3);
    expect(t.items[0]).toMatchObject({
      kind: ChatItemKind.Permission,
      permissionRequestId: "p1",
      response: expect.objectContaining({
        permissionRequestId: "p1",
        outcome: PermissionOutcome.CANCELLED,
      }),
    });
    // An answered request keeps its recorded answer.
    expect(t.items[1]).toMatchObject({
      permissionRequestId: "p2",
      response: expect.objectContaining({
        outcome: PermissionOutcome.SELECTED,
        optionId: "a",
      }),
    });
    expect(t.items[2]).toMatchObject({
      permissionRequestId: "p3",
      response: undefined,
    });
  });

  describe("activity of a session state", () => {
    // A value that no generated enum declares, as a newer protocol minor sends it.
    const UNDECLARED = 99 as AgentActivity;
    const state = (value: AgentActivity) => ({
      case: "sessionState" as const,
      value: { state: value },
    });

    test.each([AgentActivity.WORKING, AgentActivity.WAITING_FOR_PERMISSION])(
      "keeps the running turn after an unknown activity that follows %s",
      (known) => {
        const t = buildTranscript(events(state(known), state(UNDECLARED)));
        expect(t.activity).toBe(known);
        expect(isTurnRunning(t)).toBe(true);
      },
    );

    test("keeps the running turn after an unset activity", () => {
      const t = buildTranscript(
        events(state(AgentActivity.WORKING), state(AgentActivity.UNSPECIFIED)),
      );
      expect(t.activity).toBe(AgentActivity.WORKING);
      expect(isTurnRunning(t)).toBe(true);
    });

    test("ends the running turn at a recognized idle activity after an unknown one", () => {
      const t = buildTranscript(
        events(
          state(AgentActivity.WORKING),
          state(UNDECLARED),
          state(AgentActivity.IDLE),
        ),
      );
      expect(t.activity).toBe(AgentActivity.IDLE);
      expect(isTurnRunning(t)).toBe(false);
    });

    test("leaves an unknown activity as no turn when no known activity came before", () => {
      const t = buildTranscript(events(state(UNDECLARED)));
      expect(t.activity).toBe(AgentActivity.UNSPECIFIED);
      expect(isTurnRunning(t)).toBe(false);
    });

    test("keeps the events of an unknown activity in the merged sequence", () => {
      const merged = mergeEvents(events(state(AgentActivity.WORKING)), [
        create(TranscriptEventSchema, {
          sequence: 2n,
          event: state(UNDECLARED),
        }),
      ]);
      expect(merged.map((e) => e.sequence)).toEqual([1n, 2n]);
      expect(isTurnRunning(buildTranscript(merged))).toBe(true);
    });

    test("ends the running turn when the agent exits", () => {
      const t = buildTranscript(
        events(
          state(AgentActivity.WORKING),
          { case: "turnEnded", value: { stopReason: StopReason.END_TURN } },
          { case: "agentExited", value: { exitCodeUnsigned: 7 } },
        ),
      );
      expect(t.activity).toBe(AgentActivity.IDLE);
      expect(isTurnRunning(t)).toBe(false);
      expect(t.items.at(-1)).toMatchObject({
        kind: ChatItemKind.AgentExited,
        exitCode: 7,
      });
    });

    test("starts a new turn when a working state follows an agent exit", () => {
      const t = buildTranscript(
        events(
          state(AgentActivity.WORKING),
          { case: "agentExited", value: { exitCodeUnsigned: 7 } },
          { case: "hello", value: {} },
          state(AgentActivity.WORKING),
        ),
      );
      expect(t.activity).toBe(AgentActivity.WORKING);
      expect(isTurnRunning(t)).toBe(true);
    });
  });

  test("shows the tool call details that come only with a permission request", () => {
    const t = buildTranscript(
      events({
        case: "permissionRequest",
        value: {
          permissionRequestId: "p1",
          toolCallId: "t1",
          options: [
            {
              optionId: "a",
              name: "Allow",
              kind: PermissionOptionKind.ALLOW_ONCE,
            },
          ],
          toolCall: {
            toolCallId: "t1",
            title: "rm -rf build",
            kind: ToolKind.EXECUTE,
            status: ToolCallStatus.PENDING,
            rawInput: '{"command":"rm -rf build"}',
          },
        },
      }),
    );
    expect(t.items).toHaveLength(2);
    expect(t.items[0]).toMatchObject({
      kind: ChatItemKind.ToolCall,
      toolCallId: "t1",
      title: "rm -rf build",
      toolKind: ToolKind.EXECUTE,
      rawInput: '{"command":"rm -rf build"}',
    });
    expect(t.items[1]).toMatchObject({
      kind: ChatItemKind.Permission,
      toolTitle: "rm -rf build",
    });
    expect(new Set(t.items.map((i) => i.key)).size).toBe(2);
    expect(t.pendingPermissionIds).toEqual(["p1"]);
  });

  test("merges permission request details into an earlier tool call", () => {
    const t = buildTranscript(
      events(
        {
          case: "toolCall",
          value: { toolCallId: "t1", title: "Run", rawInput: "{}" },
        },
        {
          case: "permissionRequest",
          value: {
            permissionRequestId: "p1",
            toolCallId: "t1",
            toolCall: { toolCallId: "t1", title: "rm -rf build" },
          },
        },
      ),
    );
    expect(t.items).toHaveLength(2);
    expect(t.items[0]).toMatchObject({
      kind: ChatItemKind.ToolCall,
      title: "rm -rf build",
      rawInput: "{}",
    });
    expect(t.items[1]).toMatchObject({ toolTitle: "rm -rf build" });
  });

  test("records modes, options, errors, exits and unknown updates", () => {
    const t = buildTranscript(
      events(
        {
          case: "modeChanged",
          value: {
            currentModeId: "default",
            availableModes: [
              { modeId: "default", name: "Default" },
              { modeId: "plan", name: "Plan" },
            ],
            permissionMode: PermissionMode.AUTO_APPROVE,
          },
        },
        {
          case: "configOptions",
          value: { options: [{ configOptionId: "model", name: "Model" }] },
        },
        {
          case: "modeChanged",
          value: {
            currentModeId: "plan",
            availableModes: [
              { modeId: "default", name: "Default" },
              { modeId: "plan", name: "Plan" },
            ],
            permissionMode: PermissionMode.ASK,
          },
        },
        {
          case: "bridgeError",
          value: {
            kind: BridgeErrorKind.AGENT_INSTALL_FAILED,
            message: "download",
          },
        },
        { case: "inputRejected", value: { inputId: "i" } },
        { case: "turnEnded", value: { stopReason: StopReason.CANCELLED } },
        {
          case: "agentExited",
          value: { result: { case: "signal", value: "SIGKILL" } },
        },
        {
          case: "unknownUpdate",
          value: { sessionUpdate: "usage_update", rawJson: "{}" },
        },
        { case: "hello", value: {} },
        { case: "agentReady", value: {} },
      ),
    );
    expect(t.currentModeId).toBe("plan");
    expect(t.permissionMode).toBe(PermissionMode.ASK);
    expect(t.configOptions.map((o) => o.configOptionId)).toEqual(["model"]);
    expect(t.agentInstallFailed).toBe(true);
    expect(t.items.map((i) => i.kind)).toEqual([
      ChatItemKind.ModeChanged,
      ChatItemKind.BridgeError,
      ChatItemKind.InputRejected,
      ChatItemKind.TurnEnded,
      ChatItemKind.AgentExited,
      ChatItemKind.Unknown,
    ]);
    expect(t.items[0]).toMatchObject({ modeName: "Plan" });
    expect(t.lastSequence).toBe(10n);
  });

  test("uses only unsigned agent exit codes and signals", () => {
    const t = buildTranscript(
      events(
        { case: "agentExited", value: { exitCodeUnsigned: 3221225477 } },
        { case: "agentExited", value: { exitCodeUnsigned: 7 } },
        { case: "agentExited", value: {} },
        { case: "agentExited", value: { exitCodeUnsigned: 0 } },
        {
          case: "agentExited",
          value: { result: { case: "signal", value: "SIGKILL" } },
        },
      ),
    );
    expect(t.items).toMatchObject([
      { kind: ChatItemKind.AgentExited, exitCode: 3221225477 },
      { kind: ChatItemKind.AgentExited, exitCode: 7 },
      { kind: ChatItemKind.AgentExited, exitCode: undefined },
      { kind: ChatItemKind.AgentExited, exitCode: 0 },
      {
        kind: ChatItemKind.AgentExited,
        exitCode: undefined,
        signal: "SIGKILL",
      },
    ]);
  });

  test("keeps an explicit empty config options update apart from no update", () => {
    const none = buildTranscript(events({ case: "hello", value: {} }));
    expect(none.configOptionsSeen).toBe(false);
    expect(none.configOptions).toEqual([]);
    const cleared = buildTranscript(
      events(
        {
          case: "configOptions",
          value: { options: [{ configOptionId: "model", name: "Model" }] },
        },
        { case: "configOptions", value: { options: [] } },
      ),
    );
    expect(cleared.configOptionsSeen).toBe(true);
    expect(cleared.configOptions).toEqual([]);
    const replaced = buildTranscript(
      events(
        { case: "configOptions", value: { options: [] } },
        {
          case: "configOptions",
          value: { options: [{ configOptionId: "effort", name: "Effort" }] },
        },
      ),
    );
    expect(replaced.configOptionsSeen).toBe(true);
    expect(replaced.configOptions.map((o) => o.configOptionId)).toEqual([
      "effort",
    ]);
  });

  test("keeps an explicit empty mode snapshot apart from no snapshot", () => {
    const none = buildTranscript(events({ case: "hello", value: {} }));
    expect(none.modeSnapshotSeen).toBe(false);
    expect(none.availableModes).toEqual([]);
    expect(none.currentModeId).toBe("");
    const cleared = buildTranscript(
      events(
        {
          case: "modeChanged",
          value: {
            currentModeId: "plan",
            availableModes: [{ modeId: "plan", name: "Plan" }],
            permissionMode: PermissionMode.ASK,
          },
        },
        {
          case: "modeChanged",
          value: { currentModeId: "", availableModes: [] },
        },
      ),
    );
    expect(cleared.modeSnapshotSeen).toBe(true);
    expect(cleared.availableModes).toEqual([]);
    expect(cleared.currentModeId).toBe("");
    // An explicit empty mode snapshot clears the earlier permission mode.
    expect(cleared.permissionMode).toBe(PermissionMode.UNSPECIFIED);
    const replaced = buildTranscript(
      events(
        {
          case: "modeChanged",
          value: { currentModeId: "", availableModes: [] },
        },
        {
          case: "modeChanged",
          value: {
            currentModeId: "plan",
            availableModes: [{ modeId: "plan", name: "Plan" }],
          },
        },
      ),
    );
    expect(replaced.modeSnapshotSeen).toBe(true);
    expect(replaced.currentModeId).toBe("plan");
    expect(replaced.availableModes.map((m) => m.modeId)).toEqual(["plan"]);
  });

  test("records a named mode after an explicit empty mode snapshot", () => {
    const t = buildTranscript(
      events(
        {
          case: "modeChanged",
          value: {
            currentModeId: "",
            availableModes: [],
            permissionMode: PermissionMode.ASK,
          },
        },
        {
          case: "modeChanged",
          value: {
            currentModeId: "edit",
            availableModes: [{ modeId: "edit", name: "Edit" }],
            permissionMode: PermissionMode.ASK,
          },
        },
      ),
    );

    expect(t.items).toHaveLength(1);
    expect(t.items[0]).toMatchObject({
      kind: ChatItemKind.ModeChanged,
      modeName: "Edit",
      permissionMode: PermissionMode.ASK,
    });
  });

  test("keeps the known permission mode when a repeated mode snapshot omits it", () => {
    const t = buildTranscript(
      events(
        {
          case: "modeChanged",
          value: {
            currentModeId: "edit",
            availableModes: [{ modeId: "edit", name: "Edit" }],
            permissionMode: PermissionMode.ASK,
          },
        },
        {
          case: "modeChanged",
          value: {
            currentModeId: "edit",
            availableModes: [{ modeId: "edit", name: "Edit" }],
            permissionMode: PermissionMode.UNSPECIFIED,
          },
        },
      ),
    );

    expect(t.permissionMode).toBe(PermissionMode.ASK);
    expect(t.items).toEqual([]);
  });

  test("keeps a real mode change when its snapshot omits permission mode", () => {
    const t = buildTranscript(
      events(
        {
          case: "modeChanged",
          value: {
            currentModeId: "edit",
            availableModes: [
              { modeId: "edit", name: "Edit" },
              { modeId: "plan", name: "Plan" },
            ],
            permissionMode: PermissionMode.ASK,
          },
        },
        {
          case: "modeChanged",
          value: {
            currentModeId: "plan",
            availableModes: [
              { modeId: "edit", name: "Edit" },
              { modeId: "plan", name: "Plan" },
            ],
            permissionMode: PermissionMode.UNSPECIFIED,
          },
        },
      ),
    );

    expect(t.permissionMode).toBe(PermissionMode.ASK);
    expect(t.items).toHaveLength(1);
    expect(t.items[0]).toMatchObject({
      kind: ChatItemKind.ModeChanged,
      modeName: "Plan",
      permissionMode: PermissionMode.ASK,
    });
  });

  test("merges events once, in sequence order", () => {
    const [a, b, c] = events(
      { case: "agentMessageChunk", value: text("a") },
      { case: "agentMessageChunk", value: text("b") },
      { case: "agentMessageChunk", value: text("c") },
    );
    const first = mergeEvents([], [c!, a!]);
    expect(first.map((e) => e.sequence)).toEqual([1n, 3n]);
    const second = mergeEvents(first, [b!, c!]);
    expect(second.map((e) => e.sequence)).toEqual([1n, 2n, 3n]);
    expect(mergeEvents(second, [a!])).toBe(second);
  });
});

describe("markdown", () => {
  test("allows only http, https and mailto links", () => {
    expect(safeHref("https://example.com/x")).toBe("https://example.com/x");
    expect(safeHref("mailto:a@example.com")).toBe("mailto:a@example.com");
    expect(safeHref("javascript:alert(1)")).toBeUndefined();
    expect(safeHref("data:text/html,x")).toBeUndefined();
    expect(safeHref("/relative")).toBeUndefined();
  });
});

describe("diff", () => {
  test("marks removed and added lines around common lines", () => {
    const diff = diffLines("a\nb\nc\n", "a\nx\nc\n");
    expect(diff.lineEndingsChanged).toBe(false);
    expect(diff.lines).toEqual([
      { kind: DiffLineKind.Same, text: "a" },
      { kind: DiffLineKind.Removed, text: "b" },
      { kind: DiffLineKind.Added, text: "x" },
      { kind: DiffLineKind.Same, text: "c" },
    ]);
  });

  test("shows every line of a new file as added", () => {
    const diff = diffLines(undefined, "a\r\nb");
    expect(diff.lineEndingsChanged).toBe(false);
    expect(diff.lines).toEqual([
      { kind: DiffLineKind.Added, text: "a" },
      { kind: DiffLineKind.Added, text: "b" },
    ]);
  });

  test.each([
    ["CRLF to LF", "a\r\nb\r\n", "a\nb\n"],
    ["LF to CRLF", "a\nb\n", "a\r\nb\r\n"],
    ["mixed endings with equal counts", "a\r\nb\n", "a\nb\r\n"],
  ])("reports changed line endings (%s)", (_name, oldText, newText) => {
    expect(diffLines(oldText, newText)).toEqual({
      lines: [
        { kind: DiffLineKind.Same, text: "a" },
        { kind: DiffLineKind.Same, text: "b" },
      ],
      lineEndingsChanged: true,
    });
  });

  test("uses matching lines when a text edit shifts the line numbers", () => {
    expect(diffLines("a\r\nb\n", "inserted\na\nb\n")).toEqual({
      lines: [
        { kind: DiffLineKind.Added, text: "inserted" },
        { kind: DiffLineKind.Same, text: "a" },
        { kind: DiffLineKind.Same, text: "b" },
      ],
      lineEndingsChanged: true,
    });
  });

  test("keeps a bare carriage return in the line text", () => {
    expect(diffLines("a\r", "a")).toEqual({
      lines: [
        { kind: DiffLineKind.Removed, text: "a\r" },
        { kind: DiffLineKind.Added, text: "a" },
      ],
      lineEndingsChanged: false,
    });
  });

  test("compares endings in large files with matching text", () => {
    const count = Math.floor(Math.sqrt(MAX_DIFF_CELLS)) + 1;
    const lf = "shared line\n".repeat(count);
    const crlf = "shared line\r\n".repeat(count);
    const lines = Array.from({ length: count }, () => ({
      kind: DiffLineKind.Same,
      text: "shared line",
    }));
    expect(diffLines(crlf, lf)).toEqual({ lines, lineEndingsChanged: true });
    expect(diffLines(crlf, crlf)).toEqual({ lines, lineEndingsChanged: false });
  });

  test("reports a changed line ending next to a text edit in a large diff", () => {
    const count = Math.floor(Math.sqrt(MAX_DIFF_CELLS)) + 1;
    const make = (ending: string, edited: string) => [
      `kept line${ending}`,
      ...Array.from({ length: count - 2 }, (_, i) => `line ${i}\n`),
      `${edited}${ending}`,
    ];
    const oldLines = make("\n", "tail old");
    const newLines = make("\r\n", "tail new");
    // Only the shared first line changes its ending; the last line edits text.
    newLines.splice(1, count - 2, ...oldLines.slice(1, count - 1));
    const diff = diffLines(oldLines.join(""), newLines.join(""));
    expect(oldLines.length * newLines.length).toBeGreaterThan(MAX_DIFF_CELLS);
    expect(diff.lineEndingsChanged).toBe(true);
    expect(diff.lines).toHaveLength(oldLines.length + newLines.length);
    expect(diff.lines.slice(0, count)).toEqual(
      oldLines.map((line) => ({
        kind: DiffLineKind.Removed,
        text: line.replace(/\r?\n$/, ""),
      })),
    );
    // LF on both sides is the control.
    const lfNew = [...newLines];
    lfNew[0] = "kept line\n";
    lfNew[count - 1] = "tail new\n";
    expect(
      diffLines(oldLines.join(""), lfNew.join("")).lineEndingsChanged,
    ).toBe(false);
  });

  test("reports a changed ending on a repeated line in an equal-length large diff", () => {
    const count = Math.floor(Math.sqrt(MAX_DIFF_CELLS)) + 1;
    const make = (edge: string, middleEnding: string) =>
      Array.from({ length: count }, (_, i) => {
        if (i === 0 || i === count - 1) return `${edge} ${i}\n`;
        // Every interior line has the same text, so none is unique.
        return `repeated line${i === Math.floor(count / 2) ? middleEnding : "\n"}`;
      });
    const oldLines = make("old edge", "\n");
    const newLines = make("new edge", "\r\n");
    const diff = diffLines(oldLines.join(""), newLines.join(""));
    expect(oldLines.length * newLines.length).toBeGreaterThan(MAX_DIFF_CELLS);
    expect(diff.lineEndingsChanged).toBe(true);
    const text = (line: string) => line.replace(/\r?\n$/, "");
    expect(diff.lines).toEqual([
      ...oldLines.map((line) => ({
        kind: DiffLineKind.Removed,
        text: text(line),
      })),
      ...newLines.map((line) => ({
        kind: DiffLineKind.Added,
        text: text(line),
      })),
    ]);
    // LF on both sides is the control.
    const lfNew = make("new edge", "\n");
    expect(
      diffLines(oldLines.join(""), lfNew.join("")).lineEndingsChanged,
    ).toBe(false);
  });

  test("reports a changed ending on a repeated line when the line counts differ", () => {
    const count = Math.floor(Math.sqrt(MAX_DIFF_CELLS)) + 1;
    const make = (
      edge: string,
      middleEnding: string,
      length: number,
    ): string[] =>
      Array.from({ length }, (_, i) => {
        if (i === 0 || i === length - 1) return `${edge} ${i}\n`;
        return `repeated line${i === Math.floor(count / 2) ? middleEnding : "\n"}`;
      });
    for (const [oldLength, newLength] of [
      [count, count + 1],
      [count + 1, count],
    ] as const) {
      const oldLines = make("old edge", "\n", oldLength);
      const newLines = make("new edge", "\r\n", newLength);
      expect(oldLines.length * newLines.length).toBeGreaterThan(MAX_DIFF_CELLS);
      expect(
        diffLines(oldLines.join(""), newLines.join("")).lineEndingsChanged,
      ).toBe(true);
      // LF on both sides is the control.
      const lfNew = make("new edge", "\n", newLength);
      expect(
        diffLines(oldLines.join(""), lfNew.join("")).lineEndingsChanged,
      ).toBe(false);
    }
  });

  test("compares endings on swapped mixed endings and a deleted line in a large diff", () => {
    const count = Math.floor(Math.sqrt(MAX_DIFF_CELLS)) + 1;
    const body = (endingAt: (i: number) => string): string[] =>
      Array.from({ length: count }, (_, i) => `repeated line${endingAt(i)}`);
    const mixed = (i: number) => (i % 2 ? "\r\n" : "\n");
    const swapped = (i: number) => (i % 2 ? "\n" : "\r\n");
    const oldLines = ["old edge\n", ...body(mixed), "old tail\n"];
    // One repeated line fewer, different edge lines and swapped endings.
    const newLines = [
      "new edge\n",
      ...body(swapped).filter((_, i) => i !== 100),
      "new tail\n",
    ];
    expect(oldLines.length).not.toBe(newLines.length);
    expect(oldLines.length * newLines.length).toBeGreaterThan(MAX_DIFF_CELLS);
    expect(
      diffLines(oldLines.join(""), newLines.join("")).lineEndingsChanged,
    ).toBe(true);
    // LF on both sides is the control for a deleted repeated line.
    const lfOld = ["old edge\n", ...body(() => "\n"), "old tail\n"];
    const lfNew = [
      "new edge\n",
      ...body(() => "\n").filter((_, i) => i !== 100),
      "new tail\n",
    ];
    expect(diffLines(lfOld.join(""), lfNew.join("")).lineEndingsChanged).toBe(
      false,
    );
  });

  test("reports a changed ending on a repeated block that shifts by one row", () => {
    // Old: header, entries, two separators, footer. New: header, separator,
    // entries, separator, footer. The entries pair in order, and the shift
    // leaves no common prefix or suffix of the shared lines.
    const make = (
      entries: number,
      options: {
        oldEntryEnding?: string;
        newEntryEnding?: string;
        newSeparatorEnding?: string;
      },
    ) => {
      const entry = (ending: string, i: number, last: number) =>
        `entry${i === last ? ending : "\n"}`;
      const oldEnding = options.oldEntryEnding ?? "\n";
      const newEnding = options.newEntryEnding ?? "\n";
      const oldLines = [
        "old header\n",
        ...Array.from({ length: entries }, (_, i) =>
          entry(oldEnding, i, entries - 1),
        ),
        "separator\n",
        "separator\n",
        "old footer\n",
      ];
      const newLines = [
        "new header\n",
        `separator${options.newSeparatorEnding ?? "\n"}`,
        ...Array.from({ length: entries }, (_, i) =>
          entry(newEnding, i, entries - 1),
        ),
        "separator\n",
        "new footer\n",
      ];
      return { oldLines, newLines };
    };
    const run = (...args: Parameters<typeof make>) => {
      const { oldLines, newLines } = make(...args);
      return {
        oldLines,
        newLines,
        diff: diffLines(oldLines.join(""), newLines.join("")),
      };
    };
    const text = (line: string) => line.replace(/\r?\n$/, "");
    const aboveCap = run(501, { newEntryEnding: "\r\n" });
    expect(aboveCap.oldLines).toHaveLength(505);
    expect(aboveCap.newLines).toHaveLength(505);
    expect(aboveCap.oldLines.length * aboveCap.newLines.length).toBeGreaterThan(
      MAX_DIFF_CELLS,
    );
    expect(aboveCap.diff.lineEndingsChanged).toBe(true);
    // The fallback rows keep their shape: every old row, then every new row.
    expect(aboveCap.diff.lines).toEqual([
      ...aboveCap.oldLines.map((line) => ({
        kind: DiffLineKind.Removed,
        text: text(line),
      })),
      ...aboveCap.newLines.map((line) => ({
        kind: DiffLineKind.Added,
        text: text(line),
      })),
    ]);
    // The reverse conversion on the paired entry.
    expect(run(501, { oldEntryEnding: "\r\n" }).diff.lineEndingsChanged).toBe(
      true,
    );
    // All LF is the control.
    expect(run(501, {}).diff.lineEndingsChanged).toBe(false);
    // CRLF only on the inserted separator is not a conversion of a match.
    expect(
      run(501, { newSeparatorEnding: "\r\n" }).diff.lineEndingsChanged,
    ).toBe(false);
    // The same comparison below the cell limit runs the exact diff.
    const exact = run(496, { newEntryEnding: "\r\n" });
    expect(exact.oldLines.length * exact.newLines.length).toBeLessThanOrEqual(
      MAX_DIFF_CELLS,
    );
    expect(exact.diff.lineEndingsChanged).toBe(true);
    expect(run(496, {}).diff.lineEndingsChanged).toBe(false);
  });

  test("reports a changed ending when the old side shifts the other way", () => {
    // Old: header, separator, entries, separator, footer. New: header, entries,
    // two separators, footer. The converted first entry sits at a different
    // position on each side, so the same-position check cannot pair it.
    const make = (entryEnding: string, separatorEnding: string) => {
      const entries = (ending: string) =>
        Array.from(
          { length: 501 },
          (_, i) => `entry${i === 0 ? ending : "\n"}`,
        );
      const oldLines = [
        "old header\n",
        `separator${separatorEnding}`,
        ...entries("\n"),
        "separator\n",
        "old footer\n",
      ];
      const newLines = [
        "new header\n",
        ...entries(entryEnding),
        "separator\n",
        "separator\n",
        "new footer\n",
      ];
      return diffLines(oldLines.join(""), newLines.join(""));
    };
    expect(make("\r\n", "\n").lineEndingsChanged).toBe(true);
    expect(make("\n", "\n").lineEndingsChanged).toBe(false);
    // CRLF only on the skipped old separator is not a conversion of a match.
    expect(make("\n", "\r\n").lineEndingsChanged).toBe(false);
  });

  test("keeps the line ending comparison at the cell limit boundary", () => {
    const count = Math.floor(Math.sqrt(MAX_DIFF_CELLS));
    const make = (edge: string, middleEnding: string) =>
      Array.from({ length: count }, (_, i) => {
        if (i === 0 || i === count - 1) return `${edge} ${i}\n`;
        return `repeated line${i === Math.floor(count / 2) ? middleEnding : "\n"}`;
      });
    const oldLines = make("old edge", "\n");
    const newLines = make("new edge", "\r\n");
    expect(oldLines.length * newLines.length).toBeLessThanOrEqual(
      MAX_DIFF_CELLS,
    );
    expect(
      diffLines(oldLines.join(""), newLines.join("")).lineEndingsChanged,
    ).toBe(true);
  });

  test("preserves every line in order in the large diff fallback", () => {
    const numberedLineCount = Math.floor(Math.sqrt(MAX_DIFF_CELLS));
    const oldLines = [
      "shared line",
      ...Array.from({ length: numberedLineCount }, (_, i) => `old line ${i}`),
    ];
    const newLines = [
      "shared line",
      ...Array.from({ length: numberedLineCount }, (_, i) => `new line ${i}`),
    ];
    expect(oldLines.length * newLines.length).toBeGreaterThan(MAX_DIFF_CELLS);
    const diff = diffLines(oldLines.join("\n"), newLines.join("\n"));
    expect(diff.lineEndingsChanged).toBe(false);
    expect(diff.lines).toEqual([
      ...oldLines.map((text) => ({ kind: DiffLineKind.Removed, text })),
      ...newLines.map((text) => ({ kind: DiffLineKind.Added, text })),
    ]);
  });
});

describe("session list cache", () => {
  const session = (id: string, label: string) =>
    create(SessionSchema, { sessionId: id, label });
  const pages = (): InfiniteData<ListSessionsResponse> => ({
    pageParams: [""],
    pages: [
      create(ListSessionsResponseSchema, {
        sessions: [session("a", "A"), session("b", "B")],
      }),
    ],
  });

  test("replaces a changed session", () => {
    const result = updateSessionPages(pages(), "b", session("b", "B2"));
    expect(result.found).toBe(true);
    expect(result.data?.pages[0]?.sessions.map((s) => s.label)).toEqual([
      "A",
      "B2",
    ]);
  });

  test("removes a deleted session", () => {
    const result = updateSessionPages(pages(), "a", undefined);
    expect(result.data?.pages[0]?.sessions.map((s) => s.sessionId)).toEqual([
      "b",
    ]);
  });

  test("reports an unknown session", () => {
    const data = pages();
    const result = updateSessionPages(data, "c", session("c", "C"));
    expect(result).toEqual({ data, found: false });
  });
});

describe("organization settings", () => {
  const saved = draftFromSettings(
    create(OrganizationSettingsSchema, {
      allowedRunnerProfileIds: ["p1"],
      pauseDelay: durationFromMs(10 * 60_000),
      pausedSessionRetention: {
        retention: { case: "duration", value: durationFromMs(30 * 86_400_000) },
      },
      updateTime: timestampFromMs(0),
    }),
  );

  test("reads the settings into a draft", () => {
    expect(saved).toEqual({
      allowedRunnerProfileIds: ["p1"],
      pauseDelayMinutes: 10,
      retention: "days",
      retentionDays: 30,
    });
  });

  test("sends only the changed paths", () => {
    expect(settingsUpdate(saved, saved)).toBeUndefined();
    const update = settingsUpdate(saved, { ...saved, pauseDelayMinutes: 15 });
    expect(update?.paths).toEqual(["pause_delay"]);
    const unlimited = settingsUpdate(saved, {
      ...saved,
      allowedRunnerProfileIds: ["p1", "p2"],
      retention: "unlimited" as typeof saved.retention,
    });
    expect(unlimited?.paths).toEqual([
      "allowed_runner_profile_ids",
      "paused_session_retention",
    ]);
    expect(unlimited?.settings.pausedSessionRetention).toEqual({
      retention: { case: "unlimited", value: true },
    });
  });

  describe("merging the allowed runner profiles", () => {
    const profiles = (...ids: string[]) => ({
      ...saved,
      allowedRunnerProfileIds: ids,
    });
    const none = { pauseDelay: false, retentionDays: false };
    const merged = (draft: string[], incoming: string[], base = ["a"]) =>
      mergeDraft(
        profiles(...base),
        profiles(...draft),
        profiles(...incoming),
        none,
      ).allowedRunnerProfileIds;

    test("keeps a profile that another admin added next to a local addition", () => {
      expect(merged(["a", "b"], ["a", "c"])).toEqual(["a", "c", "b"]);
    });

    test("follows the incoming list when the local list is unedited", () => {
      expect(merged(["a"], ["a", "c"])).toEqual(["a", "c"]);
      expect(merged(["a"], [])).toEqual([]);
    });

    test("applies a removal by another admin and keeps a local addition", () => {
      expect(merged(["a", "b", "x"], ["a", "b"], ["a", "b"])).toEqual([
        "a",
        "b",
        "x",
      ]);
      expect(merged(["a", "b", "c"], ["a", "c"], ["a", "b", "c"])).toEqual([
        "a",
        "c",
      ]);
    });

    test("keeps a local removal while another admin adds a profile", () => {
      expect(merged([], ["a", "c"])).toEqual(["c"]);
    });

    test("does not duplicate a profile that both sides added", () => {
      expect(merged(["a", "b"], ["a", "b", "c"])).toEqual(["a", "b", "c"]);
    });

    test("sends the merged list after the merge", () => {
      const incoming = profiles("a", "c");
      const draft = mergeDraft(saved, profiles("a", "b"), incoming, none);
      expect(
        settingsUpdate(incoming, draft)?.settings.allowedRunnerProfileIds,
      ).toEqual(["a", "c", "b"]);
    });
  });

  test("validates the ranges of the control plane", () => {
    expect(validateDraft(saved, saved)).toEqual({});
    expect(
      validateDraft({ ...saved, pauseDelayMinutes: 0 }, saved).pauseDelay,
    ).toBeDefined();
    expect(
      validateDraft({ ...saved, pauseDelayMinutes: 1441 }, saved).pauseDelay,
    ).toBeDefined();
    expect(
      validateDraft({ ...saved, pauseDelayMinutes: 1.5 }, saved).pauseDelay,
    ).toBeDefined();
    expect(
      validateDraft({ ...saved, retentionDays: 366 }, saved).retentionDays,
    ).toBeDefined();
    expect(
      validateDraft(
        {
          ...saved,
          retention: "unlimited" as typeof saved.retention,
          retentionDays: null,
        },
        saved,
      ),
    ).toEqual({});
  });

  test("accepts an unchanged whole-second pause delay of the server", () => {
    // 90 seconds is valid for the control plane but not a whole minute.
    const server = { ...saved, pauseDelayMinutes: 1.5 };
    expect(validateDraft({ ...server, retentionDays: 60 }, server)).toEqual({});
  });
});

describe("credentials and secrets", () => {
  test("accepts only a JSON object of at most 64 KiB as auth.json", () => {
    const encode = (s: string) => new TextEncoder().encode(s);
    expect(authJsonError(encode('{"tokens":{}}'))).toBeUndefined();
    expect(authJsonError(encode("[]"))).toBe("credentials.error.notObject");
    expect(authJsonError(encode("{"))).toBe("credentials.error.notJson");
    const bom = [0xef, 0xbb, 0xbf];
    expect(authJsonError(new Uint8Array([...bom, ...encode("{}")]))).toBe(
      "credentials.error.notJson",
    );
    expect(authJsonError(new Uint8Array(MAX_AUTH_JSON_BYTES + 1))).toBe(
      "credentials.error.fileTooLarge",
    );
  });

  test("checks session secret name syntax and length", () => {
    expect(secretNameError("GITHUB_TOKEN")).toBeUndefined();
    expect(secretNameError("CODEX_HOME_OVERRIDE")).toBeUndefined();
    expect(secretNameError("_x1")).toBeUndefined();
    expect(secretNameError("A".repeat(128))).toBeUndefined();
    expect(secretNameError("1X")).toBe("secrets.error.namePattern");
    expect(secretNameError("A-B")).toBe("secrets.error.namePattern");
    expect(secretNameError("A".repeat(129))).toBe("secrets.error.namePattern");
  });

  test("rejects reserved names in validation and direct mock calls", async () => {
    const client = createClient(CredentialService, createMockTransport());
    const reservedNames = [
      "SANDCREW_TOKEN",
      "ANTHROPIC_API_KEY",
      "CLAUDE_CODE_OAUTH_TOKEN",
      "OPENAI_API_KEY",
      "CODEX_API_KEY",
      "CODEX_HOME",
      "IS_SANDBOX",
    ];
    const request = { organizationId: MOCK_IDS.acme, value: "fixture-value" };
    for (const reservedName of reservedNames) {
      for (const name of [
        reservedName,
        reservedName.toLowerCase(),
        reservedName[0] + reservedName.slice(1).toLowerCase(),
      ]) {
        expect(secretNameError(name)).toBe("secrets.error.nameReserved");
        await expect(
          client.setSessionSecret({ ...request, name }),
        ).rejects.toMatchObject({
          code: Code.InvalidArgument,
        });
      }
    }

    const ordinaryName = "CODEX_HOME_OVERRIDE";
    await expect(
      client.setSessionSecret({ ...request, name: ordinaryName }),
    ).resolves.toMatchObject({ secret: { name: ordinaryName } });
  });
});

describe("storage", () => {
  beforeEach(() => window.localStorage.clear());

  test("remembers the organization and the filter", () => {
    expect(readSessionFilter()).toBe(SessionFilter.Mine);
    writeSessionFilter(SessionFilter.All);
    expect(readSessionFilter()).toBe(SessionFilter.All);
    writeSelectedOrganization("org");
    expect(readSelectedOrganization()).toBe("org");
    writeSelectedOrganization(undefined);
    expect(readSelectedOrganization()).toBeUndefined();
  });
});

describe("streams", () => {
  test("stops only after terminal errors", () => {
    expect(isTerminalStreamError(new ConnectError("x", Code.NotFound))).toBe(
      true,
    );
    expect(
      isTerminalStreamError(new ConnectError("x", Code.Unauthenticated)),
    ).toBe(true);
    expect(isTerminalStreamError(new ConnectError("x", Code.Unavailable))).toBe(
      false,
    );
    expect(isTerminalStreamError(new Error("network"))).toBe(false);
  });

  test("backs off up to 30 seconds", () => {
    expect([0, 1, 2, 5, 10].map(reconnectDelayMs)).toEqual([
      1_000, 2_000, 4_000, 30_000, 30_000,
    ]);
  });
});

describe("web push", () => {
  function fakeEnvironment(
    permission: NotificationPermission,
    answer: NotificationPermission,
  ) {
    const calls: string[] = [];
    const env: PushEnvironment = {
      hasPushManager: true,
      notification: {
        permission,
        requestPermission: async () => {
          calls.push("requestPermission");
          return answer;
        },
      },
      serviceWorker: {
        register: async (url: string | URL) => {
          calls.push(`register ${String(url)}`);
          return {
            pushManager: {
              getSubscription: async () => null,
              subscribe: async (options: PushSubscriptionOptionsInit) => {
                calls.push(
                  `subscribe ${(options.applicationServerKey as Uint8Array).byteLength}`,
                );
                return {
                  endpoint: "https://push.example.com/abc",
                  getKey: (name: string) =>
                    new Uint8Array(name === "auth" ? [1, 2, 3] : [4, 5, 6])
                      .buffer,
                };
              },
            },
          } as unknown as ServiceWorkerRegistration;
        },
      },
    };
    return { env, calls };
  }

  test("reports unsupported and blocked browsers", () => {
    expect(
      pushSupport({
        hasPushManager: false,
        notification: undefined,
        serviceWorker: undefined,
      }),
    ).toBe(PushSupport.Unsupported);
    expect(pushSupport(fakeEnvironment("denied", "denied").env)).toBe(
      PushSupport.Denied,
    );
    expect(pushSupport(fakeEnvironment("default", "granted").env)).toBe(
      PushSupport.Available,
    );
  });

  test("watches the permission through focus and visibility events", () => {
    let changes = 0;
    const stop = browserPushEnvironment().watchPermission!(() => changes++);
    window.dispatchEvent(new Event("focus"));
    document.dispatchEvent(new Event("visibilitychange"));
    expect(changes).toBe(2);
    stop();
    window.dispatchEvent(new Event("focus"));
    document.dispatchEvent(new Event("visibilitychange"));
    expect(changes).toBe(2);
  });

  test("subscribes to support changes only in a supporting browser", () => {
    let watched = 0;
    let stopped = 0;
    const watchPermission = () => {
      watched++;
      return () => stopped++;
    };
    const { env } = fakeEnvironment("default", "granted");
    subscribeToPushSupport({ ...env, watchPermission }, () => {})();
    expect(watched).toBe(1);
    expect(stopped).toBe(1);
    subscribeToPushSupport(
      {
        hasPushManager: false,
        notification: undefined,
        serviceWorker: undefined,
        watchPermission,
      },
      () => {},
    )();
    expect(watched).toBe(1);
    // A fake without a change source never reports a change.
    expect(() => subscribeToPushSupport(env, () => {})()).not.toThrow();
  });

  test("asks for permission, registers the service worker and subscribes", async () => {
    const { env, calls } = fakeEnvironment("default", "granted");
    const subscribing = subscribeToPush(async () => {
      calls.push("load key");
      return bytesToBase64Url(new Uint8Array(65).buffer);
    }, env);
    // The permission request starts in the click's task, before the key
    // loads: Safari shows the prompt only during transient activation.
    expect(calls).toEqual(["requestPermission"]);
    const keys = await subscribing;
    expect(calls).toEqual([
      "requestPermission",
      "load key",
      "register /sw.js",
      "subscribe 65",
    ]);
    expect(keys).toEqual({
      endpoint: "https://push.example.com/abc",
      p256dhKey: "BAUG",
      authKey: "AQID",
    });
  });

  test("subscribes only after a new service worker is active", async () => {
    const calls: string[] = [];
    const worker = new EventTarget() as EventTarget & {
      state: ServiceWorkerState;
    };
    worker.state = "installing";
    const env: PushEnvironment = {
      hasPushManager: true,
      notification: {
        permission: "granted",
        requestPermission: async () => "granted",
      },
      serviceWorker: {
        register: async () =>
          ({
            active: null,
            installing: worker,
            waiting: null,
            pushManager: {
              getSubscription: async () => null,
              subscribe: async () => {
                calls.push(`subscribe while ${worker.state}`);
                return {
                  endpoint: "https://push.example.com/abc",
                  getKey: () => new Uint8Array([1]).buffer,
                };
              },
            },
          }) as unknown as ServiceWorkerRegistration,
      },
    };
    const subscribing = subscribeToPush(async () => "AAAA", env);
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(calls).toEqual([]);
    worker.state = "installed";
    worker.dispatchEvent(new Event("statechange"));
    // Let any early-resolving readiness continue: a subscription made while
    // the worker is only installed would be recorded here.
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(calls).toEqual([]);
    worker.state = "activated";
    worker.dispatchEvent(new Event("statechange"));
    await subscribing;
    expect(calls).toEqual(["subscribe while activated"]);
  });

  test("stops when the user closes the permission prompt without choosing", async () => {
    const { env, calls } = fakeEnvironment("default", "default");
    const error = await subscribeToPush(async () => "AAAA", env).catch(
      (e: unknown) => e,
    );
    expect(error).toBeInstanceOf(PushOptInError);
    expect((error as PushOptInError).failure).toBe(
      PushOptInFailure.PermissionNotGranted,
    );
    expect(calls).toEqual(["requestPermission"]);
  });

  test("stops when the user denies permission", async () => {
    const { env, calls } = fakeEnvironment("default", "denied");
    const error = await subscribeToPush(async () => "AAAA", env).catch(
      (e: unknown) => e,
    );
    expect(error).toBeInstanceOf(PushOptInError);
    expect((error as PushOptInError).failure).toBe(
      PushOptInFailure.PermissionDenied,
    );
    expect(calls).toEqual(["requestPermission"]);
  });

  function rotatingPush() {
    const { env } = fakeEnvironment("granted", "granted");
    const conflict = new DOMException(
      "Push options conflict",
      "InvalidStateError",
    );
    const state = {
      key: null as string | null,
      endpoint: "https://push.example.com/first",
      active: true,
      hideKey: false,
      attempts: 0,
      removals: 0,
      beforeSubscribe: undefined as (() => void) | undefined,
      remove: () => {
        state.key = null;
        return true;
      },
    };
    const getSubscription = async () =>
      state.key === null
        ? null
        : {
            endpoint: state.endpoint,
            options: {
              userVisibleOnly: true,
              applicationServerKey: state.hideKey
                ? null
                : base64UrlToBytes(state.key).buffer,
            },
            getKey: () => new Uint8Array([state.removals + 1]).buffer,
            unsubscribe: async () => {
              state.removals++;
              return state.remove();
            },
          };
    env.serviceWorker = {
      register: async () =>
        ({
          get active() {
            return state.active ? {} : null;
          },
          pushManager: {
            getSubscription,
            subscribe: async ({
              applicationServerKey,
            }: PushSubscriptionOptionsInit) => {
              state.attempts++;
              state.beforeSubscribe?.();
              const key = bytesToBase64Url(
                (applicationServerKey as Uint8Array).buffer as ArrayBuffer,
              );
              if (!state.active || (state.key !== null && state.key !== key)) {
                throw conflict;
              }
              state.key = key;
              if (state.removals > 0)
                state.endpoint = "https://push.example.com/rotated";
              return getSubscription();
            },
          },
        }) as unknown as ServiceWorkerRegistration,
    };
    return {
      state,
      conflict,
      subscribe: (key: string) => subscribeToPush(async () => key, env),
    };
  }

  test("keeps a matching subscription and replaces a stale one once", async () => {
    const { subscribe, state } = rotatingPush();
    const first = await subscribe("AQ");
    expect(await subscribe("AQ==")).toEqual(first);
    expect(state.removals).toBe(0);

    expect(await subscribe("Ag")).toEqual({
      endpoint: "https://push.example.com/rotated",
      p256dhKey: "Ag",
      authKey: "Ag",
    });
    expect(state).toMatchObject({ attempts: 4, removals: 1, key: "Ag" });
  });

  test("recovers when the old key is hidden and unsubscribe finds it already gone", async () => {
    const { subscribe, state } = rotatingPush();
    await subscribe("AQ");
    state.hideKey = true;
    state.remove = () => {
      state.key = null;
      return false;
    };
    await subscribe("Ag");
    expect(state).toMatchObject({ attempts: 3, removals: 1, key: "Ag" });
  });

  test("keeps a concurrent replacement when unsubscribe returns false", async () => {
    const { subscribe, state, conflict } = rotatingPush();
    await subscribe("AQ");
    state.remove = () => {
      state.key = "Aw";
      return false;
    };
    await expect(subscribe("Ag")).rejects.toBe(conflict);
    expect(state).toMatchObject({ attempts: 2, removals: 1, key: "Aw" });
  });

  test("preserves subscriptions after unrelated or superseded failures", async () => {
    const { subscribe, state, conflict } = rotatingPush();
    await subscribe("AQ");
    state.active = false;
    state.hideKey = true;
    await expect(subscribe("Ag")).rejects.toBe(conflict);

    state.active = true;
    state.hideKey = false;
    const unrelatedError = new DOMException(
      "Push service offline",
      "AbortError",
    );
    state.beforeSubscribe = () => {
      throw unrelatedError;
    };
    await expect(subscribe("Ag")).rejects.toBe(unrelatedError);
    expect(state).toMatchObject({ attempts: 3, removals: 0, key: "AQ" });

    // A different key can appear on the same endpoint during the attempt.
    state.beforeSubscribe = () => {
      state.key = "Aw";
    };
    await expect(subscribe("Ag")).rejects.toBe(conflict);
    expect(state).toMatchObject({ attempts: 4, removals: 0, key: "Aw" });
  });

  test("surfaces a failed replacement after one retry", async () => {
    const { subscribe, state, conflict } = rotatingPush();
    await subscribe("AQ");
    state.remove = () => {
      state.key = null;
      state.beforeSubscribe = () => {
        throw conflict;
      };
      return true;
    };
    await expect(subscribe("Ag")).rejects.toBe(conflict);
    expect(state).toMatchObject({ attempts: 3, removals: 1, key: null });
  });

  test("converts base64url keys", () => {
    expect([...base64UrlToBytes("AQID")]).toEqual([1, 2, 3]);
    expect([...base64UrlToBytes("-_8")]).toEqual([251, 255]);
    expect(bytesToBase64Url(new Uint8Array([251, 255]).buffer)).toBe("-_8");
  });

  test("names the browser", () => {
    expect(
      browserLabel(
        "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15",
      ),
    ).toBe("Safari on macOS");
    expect(
      browserLabel(
        "Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0",
      ),
    ).toBe("Firefox on Linux");
  });

  test.each([
    {
      label: "Edge on Android",
      userAgent:
        "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36 EdgA/120.0.0.0",
    },
    {
      label: "Chrome on Android",
      userAgent:
        "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36",
    },
    {
      label: "Edge on Windows",
      userAgent:
        "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 Edg/120.0.0.0",
    },
    {
      label: "Opera on Windows",
      userAgent:
        "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 OPR/106.0.0.0",
    },
    {
      label: "Chrome on Windows",
      userAgent:
        "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
    },
    {
      label: "Samsung Internet on Android",
      userAgent:
        "Mozilla/5.0 (Linux; Android 13; SM-S918B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/23.0 Chrome/115.0.0.0 Mobile Safari/537.36",
    },
    {
      label: "Chrome on iOS",
      userAgent:
        "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/120.0.6099.119 Mobile/15E148 Safari/604.1",
    },
    {
      label: "Firefox on iOS",
      userAgent:
        "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/120.0 Mobile/15E148 Safari/605.1.15",
    },
    {
      label: "Edge on iOS",
      userAgent:
        "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) EdgiOS/120.0.2210.150 Version/17.0 Mobile/15E148 Safari/604.1",
    },
    {
      label: "Safari on iOS",
      userAgent:
        "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1",
    },
  ])("labels the subscription $label", ({ label, userAgent }) => {
    expect(browserLabel(userAgent)).toBe(label);
  });

  test("recognizes mobile browser markers on iPhone and iPad", () => {
    for (const [device, cpu] of [
      ["iPhone", "CPU iPhone OS 17_0 like Mac OS X"],
      ["iPhone", "CPU iPhone OS 18_0 like Mac OS X"],
      ["iPad", "CPU OS 17_5 like Mac OS X"],
      ["iPad", "CPU OS 18_0 like Mac OS X"],
    ]) {
      const ios = (tokens: string) =>
        `Mozilla/5.0 (${device}; ${cpu}) AppleWebKit/605.1.15 (KHTML, like Gecko) ${tokens}Mobile/15E148 Safari/604.1`;

      expect(browserLabel(ios("OPT/4.0.0 "))).toBe("Opera on iOS");
      expect(browserLabel(ios("OPR/85.0.0.0 "))).toBe("Opera on iOS");
      expect(browserLabel(ios("FxiOS/131.0 "))).toBe("Firefox on iOS");
      expect(browserLabel(ios("CriOS/131.0.0.0 "))).toBe("Chrome on iOS");
      expect(browserLabel(ios("Version/17.0 "))).toBe("Safari on iOS");
    }
  });
});

describe("error codes", () => {
  const t = ((key: string) => `<${key}>`) as never;

  test("names the stable Connect code of a ConnectError", () => {
    expect(errorCodeLabel(new ConnectError("x", Code.Unavailable))).toBe(
      "unavailable",
    );
    expect(errorCodeLabel(new ConnectError("x", Code.PermissionDenied))).toBe(
      "permission_denied",
    );
  });

  test("shows no code for an error that is not a ConnectError", () => {
    expect(errorCodeLabel(new Error("x"))).toBeUndefined();
    expect(errorMessageWithCode(new Error("x"), t)).toBe("<errors.generic>");
  });

  test("appends the code to the message, or stands alone without one", () => {
    expect(
      errorMessageWithCode(new ConnectError("x", Code.Unavailable), t),
    ).toBe("<errors.unavailable> (unavailable)");
    expect(
      errorMessageWithCode(new ConnectError("x", Code.Internal), t, ""),
    ).toBe("(internal)");
  });
});
