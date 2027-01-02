// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  AgentVendor,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  SessionSchema,
  SessionService,
  WatchSessionsResponseSchema,
  type ListSessionsRequest,
  type ListSessionsResponse,
  type Session,
  type WatchSessionsResponse,
} from "@delino/sandcrew-protos/v1/session_pb";
import { create } from "@bufbuild/protobuf";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";
import { shortIdText } from "delino-ui/short-id";
import {
  focusManager,
  onlineManager,
  QueryClient,
} from "@tanstack/react-query";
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
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import german from "../i18n/messages/de.json";
import english from "../i18n/messages/en.json";
import { Console } from "./App.tsx";
import { uuidV7 } from "./api.ts";
import { AuthContextProvider } from "./auth.tsx";
import { formatTime } from "./format.ts";
import { I18nProvider } from "./i18n.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_OTHER_USER,
  MOCK_USER,
} from "./mock/mock-api.ts";
import { sessionPath } from "./router.tsx";
import { STREAM_IDLE_TIMEOUT_MS } from "./streams.ts";
import {
  afterEach as afterEachConsoleTest,
  auth,
  beforeEach as beforeEachConsoleTest,
  ACME,
  click,
  config,
  holdResponse,
  recording,
  renderConsole,
  settle,
  testQueryClient,
  type,
} from "./console-test-support.tsx";
import { COMPACT_VIEWPORT_QUERY } from "./viewport.ts";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("session list", () => {
  test("lists the caller's sessions with states and end reasons", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    const list = await screen.findByRole("list", { name: "Sessions" });
    expect(within(list).getByText("Fix the flaky upload test")).toBeTruthy();
    expect(within(list).getByText("Waiting for input")).toBeTruthy();
    expect(within(list).getByText("Paused")).toBeTruthy();
    expect(within(list).getByText("Ended: The agent exited")).toBeTruthy();
    expect(within(list).getByText("Disconnected")).toBeTruthy();
    expect(
      within(list).getByText(
        /^The sandbox will be deleted on .* unless the session resumes\./,
      ),
    ).toBeTruthy();
    expect(within(list).queryByText("Refactor the billing module")).toBeNull();
  });

  test("shows other members' sessions with All sessions and remembers the filter", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    await screen.findByRole("list", { name: "Sessions" });
    await click(screen.getByRole("radio", { name: "All sessions" }));
    const list = await screen.findByRole("list", { name: "Sessions" });
    await waitFor(() =>
      expect(
        within(list).getByText("Refactor the billing module"),
      ).toBeTruthy(),
    );
    expect(
      within(list).getAllByText(new RegExp(MOCK_OTHER_USER)).length,
    ).toBeGreaterThan(0);
    expect(window.localStorage.getItem("sandcrew.session-filter")).toBe("all");
  });

  test("shows each other session owner's id with All sessions", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sessions = [
      create(SessionSchema, {
        sessionId: "teammate-a-session",
        organizationId: ACME,
        ownerUserId: "teammate-a",
        label: "Teammate A session",
        vendor: AgentVendor.CLAUDE_CODE,
        state: SessionState.DISCONNECTED,
      }),
      create(SessionSchema, {
        sessionId: "teammate-b-session",
        organizationId: ACME,
        ownerUserId: "teammate-b",
        label: "Teammate B session",
        vendor: AgentVendor.OPENAI_CODEX,
        state: SessionState.ENDED,
      }),
    ];
    const transport: Transport = {
      ...base,
      async unary(method, ...args) {
        const response = await base.unary(method, ...args);
        if (method.name !== "ListSessions") return response;
        return {
          ...response,
          message: {
            ...(response.message as ListSessionsResponse),
            sessions,
            nextPageToken: "",
          },
        } as never;
      },
    };

    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    await click(screen.getByRole("radio", { name: "All sessions" }));
    const list = await screen.findByRole("list", { name: "Sessions" });

    expect(within(list).getByText(/teammate-a/)).toBeTruthy();
    expect(within(list).getByText(/teammate-b/)).toBeTruthy();
  });

  test("gives untitled session links their date and short ID with All sessions", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const entries = [
      {
        sessionId: "untitled-session-a",
        createdAt: create(TimestampSchema, { seconds: 1798535700n }),
      },
      {
        sessionId: "untitled-session-b",
        createdAt: create(TimestampSchema, { seconds: 1798626600n }),
      },
    ];
    const sessions = entries.map(({ sessionId, createdAt }) =>
      create(SessionSchema, {
        sessionId,
        organizationId: ACME,
        ownerUserId: MOCK_OTHER_USER,
        label: "",
        vendor: AgentVendor.CLAUDE_CODE,
        state: SessionState.DISCONNECTED,
        createdAt,
      }),
    );
    const transport: Transport = {
      ...base,
      async unary(method, ...args) {
        const response = await base.unary(method, ...args);
        if (method.name !== "ListSessions") return response;
        return {
          ...response,
          message: {
            ...(response.message as ListSessionsResponse),
            sessions,
            nextPageToken: "",
          },
        } as never;
      },
    };

    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    await click(screen.getByRole("radio", { name: "All sessions" }));
    const list = await screen.findByRole("list", { name: "Sessions" });
    await waitFor(() =>
      expect(
        within(list).getAllByRole("link", { name: /^Untitled session/ }),
      ).toHaveLength(2),
    );

    const links = within(list).getAllByRole("link", {
      name: /^Untitled session/,
    });
    for (const { sessionId, createdAt } of entries) {
      const label = links
        .map((link) => link.getAttribute("aria-label") ?? "")
        .find((value) => value.includes(shortIdText(sessionId)));
      expect(label).toContain("Untitled session");
      expect(label).toContain(formatTime(createdAt, "en"));
      expect(label).toContain(MOCK_OTHER_USER);
    }
    expect(
      new Set(links.map((link) => link.getAttribute("aria-label"))).size,
    ).toBe(2);
  });

  test.each([
    { lang: "en", catalog: english, compact: false },
    { lang: "de", catalog: german, compact: true },
  ])(
    "treats whitespace-only session labels as untitled in $lang",
    async ({ lang, catalog, compact }) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const entries = [
        {
          sessionId: "whitespace-label-session",
          label: "   ",
          createdAt: create(TimestampSchema, { seconds: 1798535700n }),
        },
        {
          sessionId: "empty-label-session",
          label: "",
          createdAt: create(TimestampSchema, { seconds: 1798626600n }),
        },
      ];
      const sessions = entries.map(({ sessionId, label, createdAt }) =>
        create(SessionSchema, {
          sessionId,
          organizationId: ACME,
          ownerUserId: MOCK_OTHER_USER,
          label,
          vendor: AgentVendor.CLAUDE_CODE,
          state: SessionState.DISCONNECTED,
          createdAt,
        }),
      );
      const transport: Transport = {
        ...base,
        async unary(method, ...args) {
          const response = await base.unary(method, ...args);
          if (method.name !== "ListSessions") return response;
          return {
            ...response,
            message: {
              ...(response.message as ListSessionsResponse),
              sessions,
              nextPageToken: "",
            },
          } as never;
        },
      };
      const originalMatchMedia = window.matchMedia;
      window.matchMedia = ((query: string) =>
        ({
          matches: compact && query === COMPACT_VIEWPORT_QUERY,
          media: query,
          onchange: null,
          addEventListener: () => {},
          removeEventListener: () => {},
          addListener: () => {},
          removeListener: () => {},
          dispatchEvent: () => false,
        }) as MediaQueryList) as typeof window.matchMedia;
      try {
        window.history.replaceState(null, "", `/orgs/${ACME}/sessions`);
        render(
          <I18nProvider initial={{ lang, messages: catalog }}>
            <AuthContextProvider value={auth()}>
              <Console
                config={config}
                transport={transport}
                queryClient={testQueryClient()}
              />
            </AuthContextProvider>
          </I18nProvider>,
        );
        await screen.findByRole("list", { name: catalog["nav.sessions"] });
        await click(
          screen.getByRole("radio", { name: catalog["sessions.all"] }),
        );
        const list = await screen.findByRole("list", {
          name: catalog["nav.sessions"],
        });
        const untitled = catalog["session.untitled"];
        await waitFor(() =>
          expect(
            within(list).getAllByRole("link", {
              name: new RegExp(`^${untitled}`),
            }),
          ).toHaveLength(2),
        );
        const links = within(list).getAllByRole("link", {
          name: new RegExp(`^${untitled}`),
        });
        for (const { sessionId } of entries) {
          const link = links.find((value) =>
            value.getAttribute("aria-label")?.includes(shortIdText(sessionId)),
          );
          expect(link).toBeTruthy();
          expect(link!.textContent).toBe(untitled);
          expect(link!.getAttribute("aria-label")).toContain(untitled);
          expect(link!.getAttribute("href")).toContain(sessionId);
        }
      } finally {
        window.matchMedia = originalMatchMedia;
        document.documentElement.lang = "en";
      }
    },
  );

  test("shows changes missed before the list stream reconnects", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let watches = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessions" && watches > 1) {
          const { sessions } = response.message as ListSessionsResponse;
          const first = sessions[0]!;
          sessions[0] = { ...first, label: "Updated before reconnect" };
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions" || ++watches > 1) return response;
        // The first stream fails after its first response.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              throw new ConnectError("connection reset", Code.Unavailable);
            }
          })(),
        };
      },
    };
    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    expect(
      await screen.findByText(
        "Updated before reconnect",
        {},
        {
          timeout: 3000,
        },
      ),
    ).toBeTruthy();
  });

  test.each([
    "missing",
    "listed",
    "another owner",
    "deleted",
    "cached",
    "failed",
  ] as const)(
    "reconciles a %s session received during the first list fetch",
    async (scenario) => {
      const base = createMockTransport();
      const initialSnapshot = holdResponse();
      const releaseSnapshot = holdResponse();
      const publishChanges = holdResponse();
      const changesDelivered = holdResponse();
      const queryClient = testQueryClient();
      const created = create(SessionSchema, {
        sessionId: "new-session",
        organizationId: ACME,
        ownerUserId: scenario === "another owner" ? "another-user" : MOCK_USER,
        label: "Created during the first fetch",
        vendor: AgentVendor.CLAUDE_CODE,
        state: SessionState.QUEUED,
      });
      let listRequests = 0;
      const transport: Transport = {
        ...base,
        async unary(method, ...args) {
          if (method.name !== "ListSessions")
            return base.unary(method, ...args);
          const request = ++listRequests;
          const response = await base.unary(method, ...args);
          const page = response.message as ListSessionsResponse;
          if (request === 1) initialSnapshot.resolve();
          if (request <= 2) await releaseSnapshot.promise;
          if (request === 2 && scenario === "failed") {
            throw new ConnectError(
              "sessions are unavailable",
              Code.Unavailable,
            );
          }
          if (request > 2 || (request === 2 && scenario === "listed")) {
            page.sessions.unshift(
              request === 2 ? { ...created, label: "Stale title" } : created,
            );
          }
          return response;
        },
        async stream(method, ...args) {
          const response = await base.stream(method, ...args);
          if (method.name !== "WatchSessions") return response;
          return {
            ...response,
            message: (async function* () {
              await initialSnapshot.promise;
              for await (const keepalive of response.message) {
                yield keepalive;
                await publishChanges.promise;
                yield create(WatchSessionsResponseSchema, {
                  event: { case: "session", value: created },
                }) as unknown as typeof keepalive;
                if (scenario === "deleted") {
                  yield create(WatchSessionsResponseSchema, {
                    event: {
                      case: "sessionDeleted",
                      value: { sessionId: created.sessionId },
                    },
                  }) as unknown as typeof keepalive;
                }
                changesDelivered.resolve();
              }
            })(),
          };
        },
      };
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport,
        cardinality: "infinite",
      });
      const waitForIdle = () =>
        waitFor(() =>
          expect(
            queryClient.getQueryCache().find({ queryKey, exact: false })?.state
              .fetchStatus,
          ).toBe("idle"),
        );
      try {
        renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
        await waitFor(() => expect(listRequests).toBe(2));
        if (scenario === "cached") {
          await act(async () => releaseSnapshot.resolve());
          await screen.findByRole("list", { name: "Sessions" });
          await waitForIdle();
        }
        await act(async () => {
          publishChanges.resolve();
          await changesDelivered.promise;
        });
        expect(listRequests).toBe(scenario === "cached" ? 3 : 2);
        await act(async () => releaseSnapshot.resolve());
        if (scenario === "failed") {
          const retry = await screen.findByRole("button", {
            name: "Try again",
          });
          expect(listRequests).toBe(2);
          await click(retry);
        }
        const list = await screen.findByRole("list", { name: "Sessions" });
        await waitForIdle();

        const needsAnotherRequest =
          scenario === "missing" ||
          scenario === "cached" ||
          scenario === "failed";
        expect(listRequests).toBe(needsAnotherRequest ? 3 : 2);
        if (needsAnotherRequest || scenario === "listed") {
          expect(within(list).getAllByRole("link")[0]?.textContent).toBe(
            created.label,
          );
        } else {
          expect(
            within(list).queryByRole("link", { name: created.label }),
          ).toBeNull();
        }
      } finally {
        initialSnapshot.resolve();
        releaseSnapshot.resolve();
        publishChanges.resolve();
      }
    },
  );

  test("reconciles the selected list when only another filter caches the live session", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    // Pick the row by id: the mock lists sessions newest first by a creation
    // time that is read from the clock per seeded session, so the first row
    // changes (and can have an empty label) when the clock ticks mid-seed.
    const row = (
      await createClient(SessionService, base).listSessions({
        organizationId: ACME,
        pageSize: 50,
      })
    ).sessions.find((s) => s.sessionId === MOCK_IDS.activeSession);
    expect(row?.label).toBeTruthy();
    const target = create(SessionSchema, { ...row!, ownerUserId: MOCK_USER });
    // My sessions omits the row while a refresh fails, as after a transient error.
    let hideFromMine = true;
    const publish = holdResponse();
    let mineRequests = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...args) {
        const response = await base.unary(method, ...args);
        if (method.name !== "ListSessions") return response;
        const input = args[3] as Partial<ListSessionsRequest>;
        if (input.owner?.case === "ownedByCaller") {
          mineRequests++;
          if (hideFromMine) {
            const page = response.message as ListSessionsResponse;
            page.sessions = page.sessions.filter(
              (s) => s.sessionId !== target.sessionId,
            );
          }
        }
        return response;
      },
      async stream(method, ...args) {
        const response = await base.stream(method, ...args);
        if (method.name !== "WatchSessions") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const keepalive of response.message) {
              yield keepalive;
              await publish.promise;
              yield create(WatchSessionsResponseSchema, {
                event: { case: "session", value: target },
              }) as unknown as typeof keepalive;
            }
          })(),
        };
      },
    };
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport });
      await screen.findByRole("list", { name: "Sessions" });
      await click(screen.getByRole("radio", { name: "All sessions" }));
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).toContain(target.label),
      );
      await click(screen.getByRole("radio", { name: "My sessions" }));
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).not.toContain(target.label),
      );
      await new Promise((resolve) => setTimeout(resolve, 100));
      const before = mineRequests;
      hideFromMine = false;
      await act(async () => publish.resolve());
      await waitFor(() => expect(mineRequests).toBeGreaterThan(before));
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).toContain(target.label),
      );
    } finally {
      publish.resolve();
    }
  });

  test("keeps a streamed deletion from the first page while loading another page", async () => {
    const base = createMockTransport({ singleRowListPages: true });
    const client = createClient(SessionService, base);
    const queryClient = testQueryClient();
    let releaseContinuation = () => {};
    const held = new Promise<void>((resolve) => {
      releaseContinuation = resolve;
    });
    let continuationStarted = false;
    let firstSessionId = "";
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessions") {
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (!input.pageToken) {
            firstSessionId = (response.message as ListSessionsResponse)
              .sessions[0]!.sessionId;
          } else {
            continuationStarted = true;
            await held;
          }
        }
        return response;
      },
    };
    const queryKey = createConnectQueryKey({
      schema: SessionService.method.listSessions,
      input: { organizationId: ACME },
      transport,
      cardinality: "infinite",
    });
    const fetchStatus = () =>
      queryClient.getQueryCache().find({ queryKey, exact: false })?.state
        .fetchStatus;
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      const title = within(list).getByRole("link").textContent!;
      await waitFor(() => expect(fetchStatus()).toBe("idle"));

      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(continuationStarted).toBe(true));
      await act(async () => {
        await client.deleteSession({
          organizationId: ACME,
          sessionId: firstSessionId,
        });
      });
      await waitFor(() =>
        expect(screen.queryByRole("link", { name: title })).toBeNull(),
      );
      expect(fetchStatus()).toBe("fetching");

      await act(async () => releaseContinuation());
      await screen.findByRole("list", { name: "Sessions" });
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      expect(screen.queryByRole("link", { name: title })).toBeNull();

      // Following every remaining continuation after the deletion loads each
      // remaining session once.
      for (let pages = 0; pages < 20; pages++) {
        const more = screen.queryByRole("button", { name: "Show more" });
        if (more === null) break;
        await click(more);
        await waitFor(() => expect(fetchStatus()).toBe("idle"));
      }
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      const loaded = within(
        screen.getByRole("list", { name: "Sessions" }),
      ).getAllByRole("link");
      const remaining: string[] = [];
      let token = "";
      do {
        const page = await client.listSessions({
          organizationId: ACME,
          owner: { case: "ownedByCaller", value: true },
          pageToken: token,
        });
        remaining.push(...page.sessions.map((row) => row.sessionId));
        token = page.nextPageToken;
      } while (token !== "");
      expect(remaining).not.toContain(firstSessionId);
      expect(loaded.map((link) => link.getAttribute("href")).sort()).toEqual(
        remaining.map((id) => sessionPath(ACME, id)).sort(),
      );
    } finally {
      releaseContinuation();
    }
  });

  test("keeps a held continuation when a matching uncached change arrives", async () => {
    const base = createMockTransport({ singleRowListPages: true });
    const client = createClient(SessionService, base);
    const queryClient = testQueryClient();
    const held = holdResponse();
    const watchEvent = holdResponse();
    let continuationStarted = false;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessions") {
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (input.pageToken) {
            continuationStarted = true;
            await held.promise;
          }
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions") return response;
        // Only the first response arrives before the test releases the rest.
        return {
          ...response,
          message: (async function* () {
            let delivered = 0;
            for await (const message of response.message) {
              if (delivered++ > 0) await watchEvent.promise;
              yield message;
            }
          })(),
        };
      },
    };
    const queryKey = createConnectQueryKey({
      schema: SessionService.method.listSessions,
      input: { organizationId: ACME },
      transport,
      cardinality: "infinite",
    });
    const listState = () =>
      queryClient.getQueryCache().find({ queryKey, exact: false })?.state;
    const fetchStatus = () => listState()?.fetchStatus;
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      expect(within(list).getAllByRole("link")).toHaveLength(1);

      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(continuationStarted).toBe(true));
      // A new session is not in the cached pages, so the list reconciles.
      await act(async () => {
        await client.createSession({
          organizationId: ACME,
          runnerProfileId: MOCK_IDS.linuxProfile,
          label: "Held continuation",
          firstMessage: "hello",
          vendor: AgentVendor.CLAUDE_CODE,
          clientRequestId: uuidV7(),
        });
      });
      // Control: the change is not delivered yet, so nothing reconciled.
      await settle();
      expect(listState()).toMatchObject({
        isInvalidated: false,
        fetchStatus: "fetching",
      });
      await act(async () => watchEvent.resolve());
      // The reconciliation met the continuation while it was still held.
      await waitFor(() =>
        expect(listState()).toMatchObject({
          isInvalidated: true,
          fetchStatus: "fetching",
        }),
      );
      await act(async () => held.resolve());
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).toContain("Held continuation"),
      );
      // The continuation page stays: the click was not discarded.
      expect(
        within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
          "link",
        ),
      ).toHaveLength(2);
    } finally {
      watchEvent.resolve();
      held.resolve();
    }
  });

  test.each(["healthy", "failed"] as const)(
    "reconciles a live session after a held continuation settles %s",
    async (outcome) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const queryClient = testQueryClient();
      const makeSession = (sessionId: string, label: string) =>
        create(SessionSchema, {
          sessionId,
          organizationId: ACME,
          ownerUserId: MOCK_USER,
          label,
          vendor: AgentVendor.CLAUDE_CODE,
          state: SessionState.ENDED,
        });
      const sessions = Array.from({ length: 51 }, (_, index) =>
        makeSession(`seed-${index}`, `Seed session ${index}`),
      );
      const arrived = makeSession("live-arrival", "New live session");
      const held = holdResponse();
      const publish = holdResponse();
      const state = {
        failContinuation: outcome === "failed",
        firstPages: 0,
        continuations: [] as string[],
      };
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          const response = await base.unary(method, ...rest);
          if (method.name !== "ListSessions") return response;
          const input = rest[3] as Partial<ListSessionsRequest>;
          const token = input.pageToken ?? "";
          const page = response.message as ListSessionsResponse;
          const pageSize = input.pageSize || 50;
          let start = 0;
          if (token !== "") {
            const last = sessions.findIndex((row) => row.sessionId === token);
            start = last === -1 ? sessions.length : last + 1;
          }
          const rows = sessions.slice(start, start + pageSize);
          page.sessions = rows;
          page.nextPageToken =
            start + rows.length < sessions.length
              ? rows[rows.length - 1]!.sessionId
              : "";
          if (token === "") {
            state.firstPages++;
            return response;
          }
          state.continuations.push(token);
          await held.promise;
          if (state.failContinuation) {
            throw new ConnectError("continuation failed", Code.Internal);
          }
          return response;
        },
        async stream(method, ...rest) {
          const response = await base.stream(method, ...rest);
          if (method.name !== "WatchSessions") return response;
          return {
            ...response,
            message: (async function* () {
              let sent = false;
              for await (const keepalive of response.message) {
                yield keepalive;
                await publish.promise;
                if (sent) continue;
                sent = true;
                yield create(WatchSessionsResponseSchema, {
                  event: { case: "session", value: arrived },
                }) as unknown as typeof keepalive;
              }
            })(),
          };
        },
      };
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport,
        cardinality: "infinite",
      });
      const listQuery = () =>
        queryClient.getQueryCache().find({ queryKey, exact: false });
      const listText = () =>
        screen.getByRole("list", { name: "Sessions" }).textContent;
      const rows = () =>
        within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
          "link",
        );
      try {
        renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
        await screen.findByRole("list", { name: "Sessions" });
        expect(rows()).toHaveLength(50);
        // The first change stream reconciles the initial first page.
        await waitFor(() => expect(state.firstPages).toBeGreaterThan(1));
        await waitFor(() =>
          expect(listQuery()?.state.fetchStatus).toBe("idle"),
        );
        const firstPagesBefore = state.firstPages;

        await click(screen.getByRole("button", { name: "Show more" }));
        await waitFor(() => expect(state.continuations).toEqual(["seed-49"]));
        // The live session joins the first page while the continuation waits.
        sessions.unshift(arrived);
        await act(async () => publish.resolve());
        await waitFor(() =>
          expect(listQuery()?.state).toMatchObject({
            isInvalidated: true,
            fetchStatus: "fetching",
          }),
        );

        await act(async () => held.resolve());
        if (outcome === "healthy") {
          await waitFor(() => expect(rows()).toHaveLength(52));
          expect(
            screen.queryByRole("button", { name: "Try again" }),
          ).toBeNull();
        } else {
          await waitFor(() => {
            expect(rows()).toHaveLength(50);
            expect(listText()).toContain("New live session");
            expect(
              screen.getByRole("button", { name: "Try again" }),
            ).toBeTruthy();
          });
          expect(
            screen.queryByRole("button", { name: "Show more" }),
          ).toBeNull();
          expect(state.continuations).toEqual(["seed-49"]);
          state.failContinuation = false;
          await click(screen.getByRole("button", { name: "Try again" }));
        }
        await waitFor(() => expect(rows()).toHaveLength(52));
        await waitFor(() =>
          expect(listQuery()?.state.fetchStatus).toBe("idle"),
        );
        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        expect(state.firstPages).toBe(firstPagesBefore + 1);
        expect(state.continuations).toEqual(["seed-49", "seed-48"]);
        const hrefs = rows().map((link) => link.getAttribute("href"));
        expect(new Set(hrefs).size).toBe(52);
        expect(hrefs.sort()).toEqual(
          sessions.map((row) => sessionPath(ACME, row.sessionId)).sort(),
        );
      } finally {
        held.resolve();
        publish.resolve();
      }
    },
  );

  test("keeps a held continuation when a replacement watch reconciles the list", async () => {
    const base = createMockTransport({ singleRowListPages: true });
    const queryClient = testQueryClient();
    const held = holdResponse();
    const watchResponse = holdResponse();
    let continuationStarted = false;
    let watches = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessions") {
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (input.pageToken) {
            continuationStarted = true;
            await held.promise;
          }
        }
        return response;
      },
      async stream(method, ...rest) {
        if (method.name === "WatchSessions") {
          watches++;
          // The first stream fails at once, so a replacement opens later.
          if (watches === 1)
            throw new ConnectError("unavailable", Code.Unavailable);
        }
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions") return response;
        // The replacement responds only when the test releases it.
        return {
          ...response,
          message: (async function* () {
            await watchResponse.promise;
            yield* response.message;
          })(),
        };
      },
    };
    const queryKey = createConnectQueryKey({
      schema: SessionService.method.listSessions,
      input: { organizationId: ACME },
      transport,
      cardinality: "infinite",
    });
    const listState = () =>
      queryClient.getQueryCache().find({ queryKey, exact: false })?.state;
    const fetchStatus = () => listState()?.fetchStatus;
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      expect(within(list).getAllByRole("link")).toHaveLength(1);

      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(continuationStarted).toBe(true));
      await waitFor(() => expect(watches).toBeGreaterThan(1), {
        timeout: 5_000,
      });
      // Control: the replacement has not responded, so nothing reconciled.
      await settle();
      expect(listState()).toMatchObject({
        isInvalidated: false,
        fetchStatus: "fetching",
      });
      // The replacement stream confirms its subscription while the page loads.
      await act(async () => watchResponse.resolve());
      await waitFor(() =>
        expect(listState()).toMatchObject({
          isInvalidated: true,
          fetchStatus: "fetching",
        }),
      );
      await act(async () => held.resolve());
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      await waitFor(() =>
        expect(
          within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
            "link",
          ),
        ).toHaveLength(2),
      );
    } finally {
      watchResponse.resolve();
      held.resolve();
    }
  });

  test("keeps an offline-paused continuation when a change reconciles the list", async () => {
    const base = createMockTransport({ singleRowListPages: true });
    const client = createClient(SessionService, base);
    const queryClient = testQueryClient();
    const pageTokens: string[] = [];
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessions") {
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (input.pageToken) pageTokens.push(input.pageToken);
        }
        return base.unary(method, ...rest);
      },
    };
    const queryKey = createConnectQueryKey({
      schema: SessionService.method.listSessions,
      input: { organizationId: ACME },
      transport,
      cardinality: "infinite",
    });
    const listQuery = () =>
      queryClient.getQueryCache().find({ queryKey, exact: false });
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      await waitFor(() => expect(listQuery()?.state.fetchStatus).toBe("idle"));
      expect(within(list).getAllByRole("link")).toHaveLength(1);

      // The browser goes offline: the click pauses the continuation fetch.
      await act(async () => onlineManager.setOnline(false));
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() =>
        expect(listQuery()?.state.fetchStatus).toBe("paused"),
      );
      expect(pageTokens).toHaveLength(0);
      // A new session is not in the cached pages, so the list reconciles.
      await act(async () => {
        await client.createSession({
          organizationId: ACME,
          runnerProfileId: MOCK_IDS.linuxProfile,
          label: "Offline continuation",
          firstMessage: "hello",
          vendor: AgentVendor.CLAUDE_CODE,
          clientRequestId: uuidV7(),
        });
      });
      await new Promise((resolve) => setTimeout(resolve, 50));
      // The reconciliation did not cancel the paused continuation.
      expect(listQuery()?.state.fetchStatus).toBe("paused");
      expect(listQuery()?.state.fetchMeta).toMatchObject({
        fetchMore: { direction: "forward" },
      });

      await act(async () => onlineManager.setOnline(true));
      await waitFor(() => expect(listQuery()?.state.fetchStatus).toBe("idle"));
      // The continuation used the held next token ...
      expect(pageTokens.length).toBeGreaterThan(0);
      // ... and the list was refreshed after the page settled.
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).toContain("Offline continuation"),
      );
      expect(
        within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
          "link",
        ),
      ).toHaveLength(2);
    } finally {
      onlineManager.setOnline(true);
    }
  });

  test("reloads the list when its first change stream starts", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    const lists = () => calls.filter((c) => c.method === "ListSessions").length;
    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    // A fresh cached list from an earlier visit is not loaded again, and
    // WatchSessions does not replay the changes that it missed.
    await waitFor(() => expect(lists()).toBe(2));
  });

  test("backs off while its change stream fails before a response", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let watches = 0;
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        if (method.name !== "WatchSessions")
          return base.stream(method, ...rest);
        watches++;
        throw new ConnectError("unavailable", Code.Unavailable);
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });

    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(`/orgs/${ACME}/sessions`, { transport });
      });
      await advance(0);
      expect(watches).toBe(1);

      await advance(999);
      expect(watches).toBe(1);
      await advance(1);
      expect(watches).toBe(2);

      await advance(1_999);
      expect(watches).toBe(2);
      await advance(1);
      expect(watches).toBe(3);
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test("reconnects a change stream that stops delivering frames", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let watches = 0;
    const transport: Transport = {
      ...base,
      async stream(method, signal, ...rest) {
        const response = await base.stream(method, signal, ...rest);
        if (method.name !== "WatchSessions") return response;
        if (++watches > 1) return response;
        // The first stream confirms the subscription and then goes silent.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              await new Promise<void>((resolve) =>
                signal?.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
              return;
            }
          })(),
        };
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(`/orgs/${ACME}/sessions`, { transport });
      });
      await advance(100);
      expect(watches).toBe(1);
      expect(screen.queryByText("Reconnecting to live updates…")).toBeNull();

      await advance(STREAM_IDLE_TIMEOUT_MS - 100);
      expect(screen.getByText("Reconnecting to live updates…")).toBeTruthy();
      expect(watches).toBe(1);

      await advance(1_000);
      expect(watches).toBe(2);
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test("withholds the Live indicator until a replacement change stream sends a frame", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport: recorded, calls } = recording(base);
    const lists = () =>
      calls.filter((call) => call.method === "ListSessions").length;
    const endFirstWatch = holdResponse();
    const replacementFrame = holdResponse();
    let watches = 0;
    const transport: Transport = {
      ...recorded,
      async stream(method, signal, ...rest) {
        const response = await recorded.stream(method, signal, ...rest);
        if (method.name !== "WatchSessions") return response;
        const watch = ++watches;
        return {
          ...response,
          message: (async function* () {
            if (watch === 1) {
              for await (const message of response.message) {
                yield message;
                await endFirstWatch.promise;
                return;
              }
              return;
            }
            await replacementFrame.promise;
            for await (const message of response.message) {
              yield message;
              await new Promise<void>((resolve) => {
                if (signal?.aborted) resolve();
                else
                  signal?.addEventListener("abort", () => resolve(), {
                    once: true,
                  });
              });
              return;
            }
          })(),
        };
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(`/orgs/${ACME}/sessions`, { transport });
      });
      await advance(100);
      expect(watches).toBe(1);
      expect(screen.getByText("Live")).toBeTruthy();
      expect(lists()).toBe(2);

      // The first watch ends cleanly; its replacement stays silent.
      await act(async () => endFirstWatch.resolve());
      await advance(1_250);
      expect(watches).toBe(2);
      expect(screen.queryByText("Live")).toBeNull();
      expect(lists()).toBe(2);

      await advance(1_250);
      expect(screen.queryByText("Live")).toBeNull();
      expect(lists()).toBe(2);

      // The first frame confirms the replacement and reconciles the list.
      await act(async () => replacementFrame.resolve());
      await advance(100);
      expect(screen.getByText("Live")).toBeTruthy();
      expect(lists()).toBe(3);
    } finally {
      endFirstWatch.resolve();
      replacementFrame.resolve();
      cleanup();
      rs.useRealTimers();
    }
  });

  test("shows a stopped change stream with the sign-in action", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        if (method.name !== "WatchSessions")
          return base.stream(method, ...rest);
        throw new ConnectError("expired", Code.Unauthenticated);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    expect(
      await screen.findByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
  });

  test("keeps a failed first load recoverable", async () => {
    const base = createMockTransport({ failFirstSessionList: true });
    let releaseWatch = () => {};
    const held = new Promise<void>((resolve) => {
      releaseWatch = resolve;
    });
    let registered = false;
    const { transport, calls } = recording({
      ...base,
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions") return response;
        return {
          ...response,
          message: (async function* () {
            await held;
            for await (const message of response.message) {
              yield message;
              yield create(WatchSessionsResponseSchema, {
                event: {
                  case: "session",
                  value: {
                    sessionId: "unseen-session",
                    organizationId: ACME,
                    ownerUserId: MOCK_USER,
                  },
                },
              }) as never;
              registered = true;
            }
          })(),
        };
      },
    });
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport });
      const retry = await screen.findByRole("button", { name: "Try again" });
      await act(async () => releaseWatch());
      await waitFor(() => expect(registered).toBe(true));
      expect(
        calls.filter((call) => call.method === "ListSessions"),
      ).toHaveLength(1);
      await click(retry);
      expect(
        await screen.findByRole("list", { name: "Sessions" }),
      ).toBeTruthy();
    } finally {
      releaseWatch();
    }
  });

  describe("live row changes keep list failures", () => {
    /**
     * A transport that fails the Show more request or a refresh on demand and
     * publishes one watch change for the first row once released.
     */
    function failingSessionList(change: "update" | "delete") {
      const base = createMockTransport({ singleRowListPages: true });
      const publish = holdResponse();
      const state = {
        failContinuation: false,
        failRefresh: false,
        firstRow: undefined as Session | undefined,
        firstPages: 0,
        tokens: [] as string[],
      };
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          const response = await base.unary(method, ...rest);
          if (method.name !== "ListSessions") return response;
          const token =
            (rest[3] as Partial<ListSessionsRequest>).pageToken ?? "";
          if (token) {
            state.tokens.push(token);
            if (state.failContinuation) {
              throw new ConnectError("continuation failed", Code.Unavailable);
            }
          } else {
            state.firstPages++;
            if (state.failRefresh) {
              throw new ConnectError("refresh failed", Code.Unavailable);
            }
            state.firstRow ??= (
              response.message as ListSessionsResponse
            ).sessions[0];
          }
          return response;
        },
        async stream(method, ...args) {
          const response = await base.stream(method, ...args);
          if (method.name !== "WatchSessions") return response;
          return {
            ...response,
            message: (async function* () {
              let delivered = false;
              for await (const keepalive of response.message) {
                yield keepalive;
                await publish.promise;
                if (delivered) continue;
                delivered = true;
                const row = state.firstRow!;
                yield create(WatchSessionsResponseSchema, {
                  event:
                    change === "update"
                      ? {
                          case: "session",
                          value: create(SessionSchema, {
                            ...row,
                            label: "Live renamed row",
                          }),
                        }
                      : {
                          case: "sessionDeleted",
                          value: { sessionId: row.sessionId },
                        },
                }) as unknown as typeof keepalive;
              }
            })(),
          };
        },
      };
      return { transport, publish, state };
    }

    async function openFailingList(change: "update" | "delete") {
      const script = failingSessionList(change);
      const queryClient = testQueryClient();
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport: script.transport,
        cardinality: "infinite",
      });
      renderConsole(`/orgs/${ACME}/sessions`, {
        transport: script.transport,
        queryClient,
      });
      await screen.findByRole("list", { name: "Sessions" });
      // The first change stream reloads the list once; wait for that.
      await waitFor(() => expect(script.state.firstPages).toBeGreaterThan(1));
      const idle = () =>
        queryClient.getQueryCache().find({ queryKey, exact: false })!.state
          .fetchStatus === "idle";
      await waitFor(() => expect(idle()).toBe(true));
      return { ...script, queryClient, queryKey, idle };
    }

    const listText = () =>
      screen.getByRole("list", { name: "Sessions" }).textContent;

    test.each(["update", "delete"] as const)(
      "keeps a failed Show more and its retry after a watched row %s",
      async (change) => {
        const { state, publish, idle } = await openFailingList(change);
        const rowLabel = state.firstRow!.label;
        // Load a second page first, so that deleting the first row leaves rows.
        await click(screen.getByRole("button", { name: "Show more" }));
        await waitFor(() => expect(state.tokens).toHaveLength(1));
        await waitFor(() => expect(idle()).toBe(true));
        state.failContinuation = true;
        await click(screen.getByRole("button", { name: "Show more" }));
        await screen.findByRole("button", { name: "Try again" });
        expect(state.tokens).toHaveLength(2);
        const rowsBefore = within(
          screen.getByRole("list", { name: "Sessions" }),
        ).getAllByRole("link").length;
        const requestsBefore = state.firstPages + state.tokens.length;

        await act(async () => publish.resolve());
        if (change === "update") {
          await waitFor(() => expect(listText()).toContain("Live renamed row"));
        } else {
          await waitFor(() => expect(listText()).not.toContain(rowLabel));
        }
        expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        expect(state.firstPages + state.tokens.length).toBe(requestsBefore);

        state.failContinuation = false;
        await click(screen.getByRole("button", { name: "Try again" }));
        await waitFor(() => expect(idle()).toBe(true));
        // The retry asked for the page that failed and appended it.
        expect(state.tokens).toHaveLength(3);
        expect(state.tokens[2]).toBe(state.tokens[1]);
        expect(state.tokens[1]).not.toBe(state.tokens[0]);
        await waitFor(() =>
          expect(
            within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
              "link",
            ),
          ).toHaveLength(change === "update" ? rowsBefore + 1 : rowsBefore),
        );
        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      },
    );

    test("keeps a failed background refresh and its retry after a watched row update", async () => {
      const { state, publish, queryClient, queryKey, idle } =
        await openFailingList("update");
      state.failRefresh = true;
      await act(async () => {
        await queryClient.refetchQueries({ queryKey });
      });
      await screen.findByText(/refresh failed/i);
      const requestsBefore = state.firstPages;

      await act(async () => publish.resolve());
      await waitFor(() => expect(listText()).toContain("Live renamed row"));
      expect(screen.getByText(/refresh failed/i)).toBeTruthy();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(state.firstPages).toBe(requestsBefore);

      state.failRefresh = false;
      await click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(idle()).toBe(true));
      expect(state.firstPages).toBe(requestsBefore + 1);
      await waitFor(() =>
        expect(screen.queryByText(/refresh failed/i)).toBeNull(),
      );
    });

    test("clears no failure of a healthy list after a watched row update", async () => {
      const { state, publish } = await openFailingList("update");
      const requestsBefore = state.firstPages;
      await act(async () => publish.resolve());
      await waitFor(() => expect(listText()).toContain("Live renamed row"));
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      expect(screen.getByRole("button", { name: "Show more" })).toBeTruthy();
      expect(state.firstPages).toBe(requestsBefore);
    });
    /**
     * A transport whose All sessions first page holds two rows and a next
     * token, with a local WatchSessions stream that the test publishes to.
     */
    function repeatedSnapshotSessionList() {
      const base = createMockTransport({ agentStepMs: 5 });
      const state = {
        failContinuation: false,
        failRefresh: false,
        firstPages: 0,
        tokens: [] as string[],
        rows: [] as Session[],
        delivered: 0,
      };
      const pending: Session[] = [];
      let wake: (() => void) | undefined;
      const publish = (session: Session) => {
        pending.push(session);
        const resolve = wake;
        wake = undefined;
        resolve?.();
      };
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name !== "ListSessions") {
            return base.unary(method, ...rest);
          }
          const token =
            (rest[3] as Partial<ListSessionsRequest>).pageToken ?? "";
          if (token) {
            state.tokens.push(token);
            if (state.failContinuation) {
              throw new ConnectError("continuation failed", Code.Unavailable);
            }
          } else {
            state.firstPages++;
            if (state.failRefresh) {
              throw new ConnectError("refresh failed", Code.Unavailable);
            }
          }
          const response = await base.unary(method, ...rest);
          if (token) return response;
          const rows = (
            response.message as ListSessionsResponse
          ).sessions.slice(0, 2);
          state.rows = rows;
          return {
            ...response,
            message: {
              ...(response.message as ListSessionsResponse),
              sessions: rows,
              nextPageToken: "next-page",
            },
          } as never;
        },
        async stream(method, ...rest) {
          const response = await base.stream(method, ...rest);
          if (method.name !== "WatchSessions") return response;
          const signal = rest[0] as AbortSignal;
          const wakeOnAbort = () => {
            const resolve = wake;
            wake = undefined;
            resolve?.();
          };
          signal.addEventListener("abort", wakeOnAbort, { once: true });
          const message = (async function* () {
            try {
              yield create(WatchSessionsResponseSchema, {
                event: { case: "keepalive", value: {} },
              });
              for (;;) {
                if (signal.aborted) return;
                if (pending.length === 0) {
                  await new Promise<void>((resolve) => {
                    wake = resolve;
                  });
                  continue;
                }
                const session = pending.shift()!;
                yield create(WatchSessionsResponseSchema, {
                  event: { case: "session", value: session },
                });
                // The consumer pulls again only after it applies the event.
                state.delivered++;
              }
            } finally {
              signal.removeEventListener("abort", wakeOnAbort);
            }
          })();
          return {
            ...response,
            message: message as unknown as typeof response.message,
          };
        },
      };
      return { transport, state, publish };
    }

    async function openRepeatedSnapshotList() {
      window.localStorage.setItem("sandcrew.session-filter", "all");
      const script = repeatedSnapshotSessionList();
      const queryClient = testQueryClient();
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport: script.transport,
        cardinality: "infinite",
      });
      renderConsole(`/orgs/${ACME}/sessions`, {
        transport: script.transport,
        queryClient,
      });
      const list = await screen.findByRole("list", { name: "Sessions" });
      expect(within(list).getAllByRole("link")).toHaveLength(2);
      // The first change stream reloads the list once; wait for that.
      await waitFor(() => expect(script.state.firstPages).toBeGreaterThan(1));
      const idle = () =>
        queryClient.getQueryCache().find({ queryKey, exact: false })!.state
          .fetchStatus === "idle";
      await waitFor(() => expect(idle()).toBe(true));
      return { ...script, queryClient, queryKey, idle };
    }

    test("keeps a failed Show more when a watched row snapshot repeats unchanged", async () => {
      const { state, publish } = await openRepeatedSnapshotList();
      const secondRow = state.rows[1]!;
      const updated = create(SessionSchema, {
        ...secondRow,
        label: "Live renamed second row",
      });
      state.failContinuation = true;
      await click(screen.getByRole("button", { name: "Show more" }));
      await screen.findByRole("button", { name: "Try again" });
      expect(state.tokens).toHaveLength(1);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      const requestsBefore = state.firstPages + state.tokens.length;

      publish(updated);
      await waitFor(() =>
        expect(listText()).toContain("Live renamed second row"),
      );
      await waitFor(() => expect(state.delivered).toBe(1));
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.firstPages + state.tokens.length).toBe(requestsBefore);

      publish(create(SessionSchema, { ...updated }));
      await waitFor(() => expect(state.delivered).toBe(2));
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.firstPages + state.tokens.length).toBe(requestsBefore);
    });

    test("keeps a failed background refresh when a watched row snapshot repeats unchanged", async () => {
      const { state, publish, queryClient, queryKey } =
        await openRepeatedSnapshotList();
      const secondRow = state.rows[1]!;
      const updated = create(SessionSchema, {
        ...secondRow,
        label: "Live renamed second row",
      });
      state.failRefresh = true;
      await act(async () => {
        await queryClient.refetchQueries({ queryKey });
      });
      await screen.findByText(/refresh failed/i);
      const requestsBefore = state.firstPages + state.tokens.length;

      publish(updated);
      await waitFor(() =>
        expect(listText()).toContain("Live renamed second row"),
      );
      await waitFor(() => expect(state.delivered).toBe(1));
      expect(screen.getByText(/refresh failed/i)).toBeTruthy();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(state.firstPages + state.tokens.length).toBe(requestsBefore);

      publish(create(SessionSchema, { ...updated }));
      await waitFor(() => expect(state.delivered).toBe(2));
      expect(screen.getByText(/refresh failed/i)).toBeTruthy();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(state.firstPages + state.tokens.length).toBe(requestsBefore);
    });

    /** Fails the Show more request of an opened list and waits for the retry. */
    async function failContinuation() {
      const opened = await openFailingList("update");
      opened.state.failContinuation = true;
      await click(screen.getByRole("button", { name: "Show more" }));
      await screen.findByRole("button", { name: "Try again" });
      expect(opened.state.tokens).toHaveLength(1);
      return opened;
    }

    /** Retries the failed continuation and checks that it asks for the same token. */
    async function expectRetryFetchesFailedPage(
      opened: Awaited<ReturnType<typeof failContinuation>>,
    ) {
      const { state, idle } = opened;
      const rowsBefore = within(
        screen.getByRole("list", { name: "Sessions" }),
      ).getAllByRole("link").length;
      state.failContinuation = false;
      await click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(idle()).toBe(true));
      expect(state.tokens).toHaveLength(2);
      expect(state.tokens[1]).toBe(state.tokens[0]);
      await waitFor(() =>
        expect(
          within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
            "link",
          ),
        ).toHaveLength(rowsBefore + 1),
      );
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    }

    test("keeps a failed Show more and its retry when the tab regains focus", async () => {
      const opened = await failContinuation();
      const { state } = opened;
      const requestsBefore = state.firstPages;

      await act(async () => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await settle();
      // The first page is not loaded again, so the failure stays.
      expect(state.firstPages).toBe(requestsBefore);
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

      await expectRetryFetchesFailedPage(opened);
    });

    test("keeps a failed Show more and its retry when a resumed watch refreshes the list", async () => {
      const opened = await failContinuation();
      const { state, idle } = opened;
      const requestsBefore = state.firstPages;
      let visibility = "visible";
      const original = Object.getOwnPropertyDescriptor(
        document,
        "visibilityState",
      );
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        get: () => visibility,
      });
      const setVisibility = (next: string) =>
        act(async () => {
          visibility = next;
          document.dispatchEvent(new Event("visibilitychange"));
        });
      try {
        // The page hides and returns: a new stream reloads the loaded pages.
        await setVisibility("hidden");
        await setVisibility("visible");
        await waitFor(() => expect(state.firstPages).toBe(requestsBefore + 1));
        await waitFor(() => expect(idle()).toBe(true));
        await settle();
        expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        expect(state.firstPages).toBe(requestsBefore + 1);

        await expectRetryFetchesFailedPage(opened);
      } finally {
        if (original) {
          Object.defineProperty(document, "visibilityState", original);
        } else {
          delete (document as { visibilityState?: string }).visibilityState;
        }
      }
    });

    test("keeps a failed Show more and its retry after switching filters", async () => {
      window.localStorage.setItem("sandcrew.session-filter", "all");
      const base = createMockTransport({ singleRowListPages: true });
      const queryClient = testQueryClient();
      const state = {
        firstPages: { all: 0, mine: 0 },
        continuations: [] as string[],
      };
      interface ControlledWatch {
        keepalive: () => void;
        end: () => void;
      }
      const watches: ControlledWatch[] = [];
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name !== "ListSessions")
            return base.unary(method, ...rest);
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (input.pageToken) {
            state.continuations.push(input.pageToken);
            throw new ConnectError("continuation failed", Code.Unavailable);
          }
          const response = await base.unary(method, ...rest);
          const page = response.message as ListSessionsResponse;
          expect(page.sessions.length).toBeGreaterThan(0);
          state.firstPages[
            input.owner?.case === "ownedByCaller" ? "mine" : "all"
          ]++;
          page.nextPageToken = "next-page";
          return response;
        },
        async stream(method, ...rest) {
          const response = await base.stream(method, ...rest);
          if (method.name !== "WatchSessions") return response;
          const signal = rest[0] as AbortSignal;
          const frames: WatchSessionsResponse[] = [];
          let wake: (() => void) | undefined;
          let ended = false;
          const wakeGenerator = () => {
            const next = wake;
            wake = undefined;
            next?.();
          };
          const abort = () => {
            ended = true;
            wakeGenerator();
          };
          signal.addEventListener("abort", abort, { once: true });
          watches.push({
            keepalive() {
              frames.push(
                create(WatchSessionsResponseSchema, {
                  event: { case: "keepalive", value: {} },
                }),
              );
              wakeGenerator();
            },
            end() {
              ended = true;
              wakeGenerator();
            },
          });
          const message = (async function* () {
            try {
              while (!signal.aborted) {
                const frame = frames.shift();
                if (frame !== undefined) {
                  yield frame;
                  continue;
                }
                if (ended) return;
                const gate = holdResponse();
                wake = gate.resolve;
                await gate.promise;
              }
            } finally {
              signal.removeEventListener("abort", abort);
            }
          })();
          return {
            ...response,
            message: message as unknown as typeof response.message,
          };
        },
      };
      const allKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport,
        cardinality: "infinite",
      });
      const activeWatch = () => {
        const watch = watches.at(-1);
        if (watch === undefined) throw new Error("no watch stream is open");
        return watch;
      };
      const idle = () =>
        waitFor(() => {
          const queries = queryClient
            .getQueryCache()
            .findAll({ queryKey: allKey });
          expect(queries.length).toBeGreaterThan(0);
          expect(
            queries.every((query) => query.state.fetchStatus === "idle"),
          ).toBe(true);
        });

      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      await screen.findByRole("button", { name: "Show more" });
      await waitFor(() => expect(watches).toHaveLength(1));
      await idle();

      // The first keepalive reconciles the healthy first page.
      const reconciledBefore = state.firstPages.all;
      await act(async () => activeWatch().keepalive());
      await waitFor(() =>
        expect(state.firstPages.all).toBe(reconciledBefore + 1),
      );
      await idle();

      await click(screen.getByRole("button", { name: "Show more" }));
      await screen.findByRole("button", { name: "Try again" });
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.continuations).toEqual(["next-page"]);

      // A clean server rotation reconciles the failed list and keeps the retry.
      await act(async () => activeWatch().end());
      await waitFor(() => expect(watches).toHaveLength(2), { timeout: 3_000 });
      const rotatedBefore = state.firstPages.all;
      await act(async () => activeWatch().keepalive());
      await waitFor(() => expect(state.firstPages.all).toBe(rotatedBefore + 1));
      await idle();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.continuations).toEqual(["next-page"]);

      // Switching filters and back keeps the failure while the page is missing.
      await click(screen.getByRole("radio", { name: "My sessions" }));
      await waitFor(() => expect(watches).toHaveLength(3));
      await act(async () => activeWatch().keepalive());
      await waitFor(() => expect(state.firstPages.mine).toBeGreaterThan(0));
      await idle();

      await click(screen.getByRole("radio", { name: "All sessions" }));
      await waitFor(() => expect(watches).toHaveLength(4));
      await act(async () => activeWatch().keepalive());
      await waitFor(() => expect(state.firstPages.all).toBeGreaterThan(0));
      await idle();
      await settle();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.continuations).toEqual(["next-page"]);
    });

    test("refreshes a healthy list when the tab regains focus", async () => {
      const { state, idle } = await openFailingList("update");
      const requestsBefore = state.firstPages;
      await act(async () => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await waitFor(() => expect(state.firstPages).toBe(requestsBefore + 1));
      await waitFor(() => expect(idle()).toBe(true));
      expect(screen.getByRole("button", { name: "Show more" })).toBeTruthy();
    });
  });

  test.each([
    ["a disconnected session", SessionState.DISCONNECTED, "Disconnected"],
    ["an unknown session", 99 as SessionState, "Unknown"],
  ])("does not count %s as active", async (_case, state, badge) => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sessions = [
      create(SessionSchema, {
        sessionId: "non-active-session",
        organizationId: ACME,
        ownerUserId: MOCK_USER,
        label: "Non-active session",
        vendor: AgentVendor.CLAUDE_CODE,
        state,
      }),
    ];
    const transport: Transport = {
      ...base,
      async unary(method, ...args) {
        const response = await base.unary(method, ...args);
        if (method.name !== "ListSessions") return response;
        return {
          ...response,
          message: {
            ...(response.message as ListSessionsResponse),
            sessions,
            nextPageToken: "",
          },
        } as never;
      },
    };

    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    const list = await screen.findByRole("list", { name: "Sessions" });
    expect(within(list).getByText(badge)).toBeTruthy();
    expect(
      screen.getByText("Active sessions").closest(".dui-stat-card")
        ?.textContent,
    ).toBe("Active sessions0");
  });

  test("marks KPI summary cards as loaded sessions only while more pages exist", async () => {
    const transport = createMockTransport({ singleRowListPages: true });
    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("button", { name: "Show more" });
    expect(screen.getAllByText("Loaded sessions only")).toHaveLength(4);

    while (screen.queryByRole("button", { name: "Show more" }) !== null) {
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() =>
        expect(
          screen
            .queryByRole("button", { name: "Show more" })
            ?.hasAttribute("disabled"),
        ).not.toBe(true),
      );
    }

    await waitFor(() =>
      expect(screen.queryByText("Loaded sessions only")).toBeNull(),
    );
  });

  describe("continuation tokens", () => {
    /**
     * Serves ListSessions from a token script: each page holds one row named
     * after its request token and returns the scripted next token.
     */
    function scriptedSessionPages(next: Record<string, string>) {
      const base = createMockTransport({ singleRowListPages: true });
      const requests: string[] = [];
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          const response = await base.unary(method, ...rest);
          if (method.name !== "ListSessions") return response;
          const token = (rest[3] as Partial<ListSessionsRequest>).pageToken;
          const page = response.message as ListSessionsResponse;
          requests.push(token ?? "");
          const row = page.sessions[0]!;
          page.sessions = [
            create(SessionSchema, {
              ...row,
              sessionId: `page-${token || "first"}`,
              label: `Page ${token || "first"}`,
            }),
          ];
          page.nextPageToken = next[token ?? ""] ?? "";
          return response;
        },
      };
      return { transport, next, requests };
    }

    async function openList(
      script: ReturnType<typeof scriptedSessionPages>,
    ): Promise<{
      queryClient: QueryClient;
      state: () => {
        status: string;
        fetchStatus: string;
        pages: string[];
        error: unknown;
      };
    }> {
      const { transport } = script;
      const queryClient = testQueryClient();
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport,
        cardinality: "infinite",
      });
      const query = () =>
        queryClient.getQueryCache().find({ queryKey, exact: false })!;
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      await screen.findByRole("list", { name: "Sessions" });
      // The first change stream reloads the list once; wait for that.
      await waitFor(() => expect(script.requests.length).toBeGreaterThan(1));
      await waitFor(() => expect(query().state.fetchStatus).toBe("idle"));
      return {
        queryClient,
        state: () => ({
          status: query().state.status,
          fetchStatus: query().state.fetchStatus,
          pages: (
            (query().state.data as { pages: ListSessionsResponse[] }).pages ??
            []
          ).flatMap((page) => page.sessions.map((s) => s.sessionId)),
          error: query().state.error,
        }),
      };
    }

    const rows = () =>
      within(screen.getByRole("list", { name: "Sessions" }))
        .getAllByRole("link")
        .map((link) => link.textContent);

    test("rejects a token that the same page repeats and keeps the accepted pages", async () => {
      const script = scriptedSessionPages({ "": "A", A: "A" });
      const list = await openList(script);
      expect(list.state().pages).toEqual(["page-first"]);

      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().fetchStatus).toBe("idle"));
      const error = list.state().error as ConnectError;
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.Internal);
      expect(list.state().pages).toEqual(["page-first"]);
      expect(rows()).toHaveLength(1);

      // The retry loads the page again once the server recovers.
      script.next.A = "";
      await click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(2));
      expect(list.state().error).toBeNull();
      expect(rows()).toHaveLength(2);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    });

    test("rejects a token cycle back to an earlier page", async () => {
      const script = scriptedSessionPages({ "": "A", A: "B", B: "A" });
      const list = await openList(script);
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(2));
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().fetchStatus).toBe("idle"));
      expect((list.state().error as ConnectError).code).toBe(Code.Internal);
      expect(list.state().pages).toEqual(["page-first", "page-A"]);
      expect(rows()).toHaveLength(2);
    });

    test("keeps the previous pages when a refresh repeats a token", async () => {
      const script = scriptedSessionPages({ "": "A", A: "B", B: "" });
      const list = await openList(script);
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(2));
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(3));
      const before = rows();

      script.next.B = "A";
      await act(async () => {
        await list.queryClient.invalidateQueries();
      });
      await waitFor(() => expect(list.state().fetchStatus).toBe("idle"));
      expect((list.state().error as ConnectError).code).toBe(Code.Internal);
      expect(list.state().pages).toEqual(["page-first", "page-A", "page-B"]);
      expect(rows()).toEqual(before);
    });

    test("lets a healthy reload reuse the tokens of the earlier traversal", async () => {
      const script = scriptedSessionPages({ "": "A", A: "B", B: "" });
      const list = await openList(script);
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(2));
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(3));

      const before = script.requests.length;
      await act(async () => {
        await list.queryClient.invalidateQueries();
      });
      await waitFor(() => expect(list.state().fetchStatus).toBe("idle"));
      expect(script.requests.length).toBeGreaterThanOrEqual(before + 3);
      expect(list.state().error).toBeNull();
      expect(list.state().pages).toEqual(["page-first", "page-A", "page-B"]);
      expect(rows()).toHaveLength(3);
      // The empty token ends the list.
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    });
  });

  test("shows an empty state", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/sessions`);
    expect(await screen.findByText("You have no sessions yet")).toBeTruthy();
  });

  test("keeps Show more and avoids the organization-empty message when watched deletions clear a loaded page", async () => {
    window.localStorage.setItem("sandcrew.session-filter", "all");
    const base = createMockTransport();
    const queryClient = testQueryClient();
    const session = (sessionId: string, label: string) =>
      create(SessionSchema, {
        sessionId,
        organizationId: ACME,
        ownerUserId: MOCK_USER,
        label,
        vendor: AgentVendor.CLAUDE_CODE,
        state: SessionState.ENDED,
      });
    const loaded = Array.from({ length: 50 }, (_, index) =>
      session(`loaded-${index}`, `Loaded session ${index}`),
    );
    const older = session("older-session", "Older session");
    const deleted = holdResponse();
    let firstPageRequests = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name !== "ListSessions") return response;
        const input = rest[3] as Partial<ListSessionsRequest>;
        const page = response.message as ListSessionsResponse;
        if (input.pageToken === "older") {
          page.sessions = [older];
          page.nextPageToken = "";
        } else {
          firstPageRequests++;
          page.sessions = loaded;
          page.nextPageToken = "older";
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions") return response;
        return {
          ...response,
          message: (async function* () {
            let sent = false;
            for await (const message of response.message) {
              yield message;
              if (sent) continue;
              await deleted.promise;
              sent = true;
              for (const row of loaded) {
                yield create(WatchSessionsResponseSchema, {
                  event: {
                    case: "sessionDeleted",
                    value: { sessionId: row.sessionId },
                  },
                }) as unknown as typeof message;
              }
            }
          })(),
        };
      },
    };
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      expect(within(list).getAllByRole("link")).toHaveLength(50);
      // Wait for the first watch response to reload the list.
      await waitFor(() => expect(firstPageRequests).toBeGreaterThan(1));
      const showMore = screen.getByRole("button", { name: "Show more" });
      await waitFor(() =>
        expect(showMore.hasAttribute("disabled")).toBe(false),
      );

      await act(async () => deleted.resolve());
      await waitFor(() =>
        expect(screen.queryByRole("list", { name: "Sessions" })).toBeNull(),
      );
      expect(
        await screen.findByText("No sessions among those loaded so far"),
      ).toBeTruthy();
      expect(
        screen.queryByText("The organization has no sessions yet"),
      ).toBeNull();
      expect(screen.getByRole("button", { name: "Show more" })).toBeTruthy();

      await click(screen.getByRole("button", { name: "Show more" }));
      const olderList = await screen.findByRole("list", {
        name: "Sessions",
      });
      expect(within(olderList).getByText("Older session")).toBeTruthy();
      expect(
        screen.queryByText("No sessions among those loaded so far"),
      ).toBeNull();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    } finally {
      deleted.resolve();
    }
  });
});

describe("session list after a pending first read", () => {
  // The first list read starts before the session mutation replies, so its
  // snapshot lacks the new session. The watch is unavailable, so only the
  // invalidation after the mutation can reload the list.
  test.each(["create", "restart"] as const)(
    "reloads an uncached list whose first read began before a %s reply",
    async (scenario) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const mutationName =
        scenario === "create"
          ? "CreateSession"
          : "RestartSessionFromTranscript";
      const mutationGate = holdResponse();
      const listGate = holdResponse();
      const listSnapshotTaken = holdResponse();
      const mutationDone = holdResponse();
      let listRequests = 0;
      let firstRowCount = -1;
      const transport: Transport = {
        ...base,
        async unary(method, ...args) {
          if (method.name === mutationName) {
            await mutationGate.promise;
            const response = await base.unary(method, ...args);
            mutationDone.resolve();
            return response;
          }
          if (method.name !== "ListSessions")
            return base.unary(method, ...args);
          const request = ++listRequests;
          const response = await base.unary(method, ...args);
          if (request === 1) {
            firstRowCount = (response.message as ListSessionsResponse).sessions
              .length;
            listSnapshotTaken.resolve();
            await listGate.promise;
          }
          return response;
        },
        async stream(method, ...args) {
          if (method.name === "WatchSessions") {
            throw new ConnectError("watch is unavailable", Code.Unavailable);
          }
          return base.stream(method, ...args);
        },
      };
      try {
        if (scenario === "create") {
          renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
          await type(
            await screen.findByRole("textbox", { name: "First message" }),
            "Clone the repository",
          );
          await click(screen.getByRole("button", { name: "Start session" }));
        } else {
          renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
            transport,
          });
          const ended = await screen.findByRole("region", {
            name: "Session ended",
          });
          await type(
            within(ended).getByRole("textbox", {
              name: "First message of the new session",
            }),
            "Continue",
          );
          await click(
            within(ended).getByRole("button", {
              name: "Start new session from transcript",
            }),
          );
        }
        const nav = await screen.findByRole("navigation", {
          name: "Organization",
        });
        await click(within(nav).getByRole("link", { name: "Sessions" }));
        await listSnapshotTaken.promise;
        expect(listRequests).toBe(1);

        await act(async () => mutationGate.resolve());
        await mutationDone.promise;
        await settle();
        await act(async () => listGate.resolve());

        const list = await screen.findByRole("list", { name: "Sessions" });
        await waitFor(() =>
          expect(within(list).getAllByRole("link")).toHaveLength(
            firstRowCount + 1,
          ),
        );
        expect(listRequests).toBe(2);
      } finally {
        mutationGate.resolve();
        listGate.resolve();
      }
    },
  );
});
