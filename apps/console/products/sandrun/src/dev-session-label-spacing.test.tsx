// SPDX-License-Identifier: Apache-2.0
// Dev session labels can contain leading, trailing and repeated spaces. The
// dev sessions table and mobile cards keep the exact label text and render its
// spacing so labels that differ only by whitespace remain distinguishable.
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import { GuestOs, RequestState } from "@delino/sandrun-protos/v1/common_pb";
import {
  DevSessionSchema,
  DevSessionService,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rstest,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { shortIdText } from "delino-ui/short-id";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

const LABELS = ["linux tests", "linux  tests", "  linux tests  "] as const;
const SESSION_IDS = [
  "0193b000-0000-7000-8000-000000001001",
  "0193b000-0000-7000-8000-000000001002",
  "0193b000-0000-7000-8000-000000001003",
] as const;
const at = timestampFromMs(Date.UTC(2026, 11, 28, 12, 0));

const css = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), "index.css"),
  "utf8",
);

function declarations(selector: string) {
  const start = css.indexOf(`\n${selector} {`);
  expect(start).toBeGreaterThan(-1);
  return css.slice(start, css.indexOf("}", start));
}

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  rstest.restoreAllMocks();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

/** The mock API with three running dev sessions whose labels differ in spacing. */
function labelSpacingTransport() {
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name !== DevSessionService.method.listDevSessions.name) {
        return response;
      }
      const devSessions = LABELS.map((label, index) =>
        create(DevSessionSchema, {
          devSessionId: SESSION_IDS[index],
          organizationId: MOCK_IDS.acme,
          runnerProfileId: MOCK_IDS.devProfile,
          runnerProfileName: "linux-dev",
          ownerUserId: MOCK_USER,
          label,
          guestOs: GuestOs.LINUX,
          workspacePath: "/work",
          state: RequestState.RUNNING,
          queuedAt: at,
          startedAt: at,
        }),
      );
      return {
        ...response,
        message: {
          ...response.message,
          devSessions,
          nextPageToken: "",
        },
      } as typeof response;
    },
  };
  return transport;
}

function renderDevSessions(mobile: boolean, transport: Transport) {
  rstest.spyOn(window, "matchMedia").mockImplementation(
    (query) =>
      ({
        matches: query === MOBILE_TABLE_QUERY ? mobile : false,
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList,
  );
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/dev-sessions`);
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClient = client;
  const auth: Auth = {
    isAuthenticated: true,
    isLoading: false,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
  return client;
}

describe("dev session label spacing", () => {
  test.each([
    { layout: "table", mobile: false },
    { layout: "cards", mobile: true },
  ] as const)(
    "renders the exact label spacing in $layout titles",
    async ({ mobile }) => {
      renderDevSessions(mobile, labelSpacingTransport());
      const container = mobile
        ? await screen.findByRole("list", { name: "Dev sessions" })
        : await screen.findByRole("table", { name: "Dev sessions" });
      const rows = mobile
        ? within(container).getAllByRole("listitem")
        : within(container).getAllByRole("row").slice(1);
      expect(rows).toHaveLength(LABELS.length);

      rows.forEach((row, index) => {
        const label = LABELS[index];
        const title = mobile
          ? row.querySelector<HTMLElement>(".data-card-title")
          : row.querySelector<HTMLElement>("td");
        expect(title).not.toBeNull();
        const labelText =
          title?.querySelector<HTMLElement>(".dev-session-label");
        expect(labelText?.textContent).toBe(label);
        expect(title?.textContent).toBe(
          `${label} ${shortIdText(SESSION_IDS[index])}`,
        );
      });
      expect(new Set(rows.map((row) => row.textContent)).size).toBe(
        LABELS.length,
      );
      expect(declarations(".dev-session-label")).toContain(
        "white-space: pre-wrap;",
      );
      expect(declarations(".dev-session-label")).toContain(
        "overflow-wrap: anywhere;",
      );
    },
  );
});
