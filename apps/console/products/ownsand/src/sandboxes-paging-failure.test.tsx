// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type ListSandboxesResponse,
  type Sandbox,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { invalidateServices, POLL_INTERVAL_MS } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
  // The toaster is module state outside the rendered tree.
  toast.dismiss();
});

/** The error notices of the page (the toaster region also has an empty alert). */
const notices = () => document.querySelectorAll(".notice-error");
const FAILED_TEXT = "Something went wrong. Try again.";

const PARTIAL =
  "The search is partial. It covers only the sandboxes loaded so far.";

async function search(value: string) {
  await act(async () => {
    fireEvent.input(
      screen.getByRole("searchbox", { name: "Search sandboxes" }),
      { target: { value } },
    );
  });
}

/** Searches for a value that no sandbox of the mock matches. */
const searchWithoutMatch = () => search("no-such-sandbox");

function expectPartialSearch() {
  expect(screen.getByText(PARTIAL)).toBeTruthy();
  expect(screen.getByText("No match in the loaded sandboxes")).toBeTruthy();
  expect(screen.queryByText("No sandboxes match")).toBeNull();
}

/** The sandbox rows, read from the DOM (a role query over 50 rows is slow). */
const rows = () => document.querySelectorAll("tbody tr");

/**
 * Records the `page_token` of every `ListSandboxes` request. While
 * `state.failLater` is set, every request that has a token (every page after
 * the first one) fails with `state.code`; `state.failFirst` fails the request
 * without a token instead.
 */
function failingTransport(firstRowState?: SandboxState) {
  const mock = createMockTransport({ extraSandboxes: 48 });
  const state = {
    tokens: [] as string[],
    failLater: false,
    failFirst: false,
    code: Code.Internal,
    firstRowState,
  };
  const transport: Transport = {
    ...mock,
    async unary(m, ...rest) {
      if (m.name !== "ListSandboxes") return mock.unary(m, ...rest);

      const token = (rest[3] as { pageToken: string }).pageToken;
      state.tokens.push(token);
      if (token === "" ? state.failFirst : state.failLater) {
        throw new ConnectError("the page failed", state.code);
      }
      const response = await mock.unary(m, ...rest);
      if (token === "" && state.firstRowState !== undefined) {
        const { sandboxes } = response.message as ListSandboxesResponse;
        sandboxes[0]!.state = state.firstRowState;
      }
      return response;
    },
  };
  return { transport, state };
}

/** Opens the list on its full first page and clicks Show more while the next page fails. */
async function showMoreThatFails(
  code = Code.Internal,
  firstRowState?: SandboxState,
) {
  const { transport, state } = failingTransport(firstRowState);
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
  const more = await screen.findByRole("button", { name: "Show more" }, WAIT);
  expect(rows()).toHaveLength(50);
  state.failLater = true;
  state.code = code;
  await act(async () => {
    fireEvent.click(more);
  });
  return state;
}

describe("sandboxes page when a Show more request fails", () => {
  test(
    "keeps the loaded-page statistics marked as partial after a continuation fails",
    async () => {
      await showMoreThatFails();
      expect(
        screen.getByText("Counts include only the sandboxes loaded so far."),
      ).toBeTruthy();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  for (const settling of [SandboxState.CREATING, SandboxState.DELETING]) {
    test(
      `pauses polling while a ${SandboxState[settling]} row has a continuation error`,
      async () => {
        rs.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
        const state = await showMoreThatFails(Code.Internal, settling);

        await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
        const failedToken = state.tokens[1];
        expect(failedToken).toBeTruthy();
        await act(async () => {
          rs.advanceTimersByTime(2 * POLL_INTERVAL_MS);
        });
        expect(state.tokens).toEqual(["", failedToken]);
        expect(notices()[0]?.textContent).toContain(FAILED_TEXT);
        expect(notices()[0]?.textContent).not.toContain("refresh");
        expect(rows()).toHaveLength(50);

        state.failLater = false;
        const retry = screen.getByRole("button", { name: "Try again" });
        const more = screen.getByRole("button", { name: "Show more" });
        await act(async () => {
          fireEvent.click(retry);
          fireEvent.click(retry);
          fireEvent.click(more);
        });
        await waitFor(() => expect(rows()).toHaveLength(51), WAIT);
        expect(notices()).toHaveLength(0);
        expect(state.tokens).toEqual(["", failedToken, failedToken]);
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

        state.firstRowState = SandboxState.RUNNING;
        await act(async () => {
          rs.advanceTimersByTime(POLL_INTERVAL_MS);
        });
        const afterPoll = ["", failedToken, failedToken, "", failedToken];
        expect(state.tokens).toEqual(afterPoll);
        await waitFor(
          () => expect(rows()[0]?.textContent).toContain("Running"),
          WAIT,
        );
        await act(async () => {
          rs.advanceTimersByTime(POLL_INTERVAL_MS);
        });
        expect(state.tokens).toEqual(afterPoll);
        expect(rows()).toHaveLength(51);
      },
      4 * WAIT.timeout + TEST_SETUP_MS,
    );
  }

  test(
    "a failed retry keeps the error and the rows",
    async () => {
      const state = await showMoreThatFails();
      await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await waitFor(() => expect(state.tokens).toHaveLength(3), WAIT);
      await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
      const failedToken = state.tokens[1];
      expect(failedToken).toBeTruthy();
      expect(state.tokens[2]).toBe(failedToken);
      // The notice of the first failure also matches; wait until the retry
      // has settled and its button can be used again.
      await waitFor(
        () =>
          expect(
            (
              screen.getByRole("button", {
                name: "Try again",
              }) as HTMLButtonElement
            ).disabled,
          ).toBe(false),
        WAIT,
      );
      expect(notices()).toHaveLength(1);
      expect(notices()[0]?.textContent).toContain(FAILED_TEXT);
      // A full-list refresh failure would also contain the failure text.
      expect(notices()[0]?.textContent).not.toContain("refresh");
      expect(rows()).toHaveLength(50);

      // A search over the rows of a failed continuation is partial.
      await searchWithoutMatch();
      expectPartialSearch();
      await search("");

      // The visible retry still targets the failed continuation token.
      state.failLater = false;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await waitFor(() => expect(rows()).toHaveLength(51), WAIT);
      expect(notices()).toHaveLength(0);
      expect(state.tokens).toEqual(["", failedToken, failedToken, failedToken]);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  for (const [code, message] of [
    [
      Code.NotFound,
      "This item was not found, or you no longer have access to it.",
    ],
    [Code.PermissionDenied, "You do not have permission to do this."],
    [Code.Unauthenticated, "Your session ended. Sign in again."],
  ] as const) {
    test(
      `hides the list and Show more after ${Code[code]}`,
      async () => {
        await showMoreThatFails(code);
        await screen.findByText(message, {}, WAIT);
        expect(rows()).toHaveLength(0);
        expect(notices()).toHaveLength(1);
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
        if (code === Code.Unauthenticated) {
          expect(
            screen.getByRole("button", { name: "Sign in with Delino" }),
          ).toBeTruthy();
        }
      },
      2 * WAIT.timeout + TEST_SETUP_MS,
    );
  }
});

describe("sandboxes page when the first page fails", () => {
  test(
    "shows the initial error and its retry reads the first page again",
    async () => {
      const { transport, state } = failingTransport();
      state.failFirst = true;
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
      await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
      expect(notices()[0]?.textContent).toContain(FAILED_TEXT);
      expect(rows()).toHaveLength(0);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

      state.failFirst = false;
      const before = state.tokens.length;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await screen.findByRole("button", { name: "Show more" }, WAIT);
      expect(rows()).toHaveLength(50);
      expect(state.tokens.slice(before)).toEqual([""]);
    },
    2 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("sandboxes page when a list refresh fails", () => {
  for (const code of [Code.PermissionDenied, Code.Internal]) {
    test(
      `handles the loaded list and Show more after ${Code[code]}`,
      async () => {
        const queryClient = new QueryClient({
          defaultOptions: { queries: { retry: false } },
        });
        const { transport, state } = failingTransport();
        renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
          queryClient,
          transport,
        });
        await screen.findByRole("button", { name: "Show more" }, WAIT);
        expect(rows()).toHaveLength(50);
        expect(state.tokens).toEqual([""]);

        state.failFirst = true;
        state.code = code;
        await act(async () => {
          await invalidateServices(queryClient, SandboxService);
        });
        await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
        expect(state.tokens).toEqual(["", ""]);

        if (code === Code.Internal) {
          expect(notices()[0]?.textContent).toContain(
            "The last refresh failed",
          );
          expect(rows()).toHaveLength(50);
          expect(
            screen.getByRole("button", { name: "Show more" }),
          ).toBeTruthy();
          return;
        }

        expect(notices()[0]?.textContent).toContain(
          "You do not have permission to do this.",
        );
        expect(rows()).toHaveLength(0);
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
        // The error offers no retry; a later refetch starts at the first page.
        state.failFirst = false;
        await act(async () => {
          await invalidateServices(queryClient, SandboxService);
        });
        await screen.findByRole("button", { name: "Show more" }, WAIT);
        expect(rows()).toHaveLength(50);
        expect(state.tokens).toEqual(["", "", ""]);
      },
      (code === Code.Internal ? 2 : 3) * WAIT.timeout + TEST_SETUP_MS,
    );
  }
});

/**
 * Gives each first page its own continuation token and rejects the token of
 * the first one with `invalid_argument`, as a server does for a stale token.
 * While `state.failFirst` is set, a first page fails; while `state.hold` is
 * set, a request waits for it.
 */
function rejectingTransport() {
  const mock = createMockTransport({ extraSandboxes: 48 });
  const state = {
    tokens: [] as string[],
    firstPages: 0,
    failFirst: false,
    hold: null as Promise<void> | null,
  };
  const transport: Transport = {
    ...mock,
    async unary(m, signal, timeout, header, input, contextValues) {
      const send = (request: typeof input) =>
        mock.unary(m, signal, timeout, header, request, contextValues);
      if (m.name !== "ListSandboxes") return send(input);

      const request = input as typeof input & { pageToken: string };
      const [token = "", page] = request.pageToken.split("#");
      state.tokens.push(request.pageToken);
      await state.hold;
      if (request.pageToken === "") {
        if (state.failFirst) {
          throw new ConnectError("the page failed", Code.Unavailable);
        }
      } else if (page === "1") {
        throw new ConnectError("invalid page token", Code.InvalidArgument);
      }
      const response = await send({ ...request, pageToken: token });
      const message = response.message as ListSandboxesResponse;
      if (message.nextPageToken !== "") {
        state.firstPages += 1;
        message.nextPageToken += `#${state.firstPages}`;
      }
      return response;
    },
  };
  return { transport, state };
}

describe("sandboxes page when the server rejects the Show more token", () => {
  for (const restartFails of [false, true]) {
    test(
      `restarts from the first page${restartFails ? " after a restart that fails" : ""} without sending the rejected token again`,
      async () => {
        const { transport, state } = rejectingTransport();
        renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
        const more = await screen.findByRole(
          "button",
          { name: "Show more" },
          WAIT,
        );
        await act(async () => {
          fireEvent.click(more);
        });
        await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
        const rejected = state.tokens[1]!;
        expect(state.tokens).toEqual(["", rejected]);
        expect(rows()).toHaveLength(50);
        // Show more would send the rejected token again.
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        await searchWithoutMatch();
        expectPartialSearch();
        await search("");

        let release = () => {};
        state.failFirst = restartFails;
        state.hold = new Promise<void>((resolve) => {
          release = resolve;
        });
        await act(async () => {
          fireEvent.click(screen.getByRole("button", { name: "Try again" }));
        });
        await waitFor(() => expect(state.tokens).toHaveLength(3), WAIT);
        expect(state.tokens[2]).toBe("");
        // The rows stay, and the rejected request is no refresh failure.
        expect(rows()).toHaveLength(50);
        expect(notices()).toHaveLength(1);
        expect(screen.queryByText(/The last refresh failed/)).toBeNull();
        state.hold = null;
        await act(async () => {
          release();
        });

        if (restartFails) {
          await screen.findByText(/The last refresh failed/, {}, WAIT);
          expect(rows()).toHaveLength(50);
          expect(
            screen.queryByRole("button", { name: "Show more" }),
          ).toBeNull();
          state.failFirst = false;
          // The notice of the rejected token is the last one on the page.
          await act(async () => {
            fireEvent.click(
              screen.getAllByRole("button", { name: "Try again" }).at(-1)!,
            );
          });
        }

        const restored = await screen.findByRole(
          "button",
          { name: "Show more" },
          WAIT,
        );
        expect(notices()).toHaveLength(0);
        await act(async () => {
          fireEvent.click(restored);
        });
        await waitFor(() => expect(rows()).toHaveLength(51), WAIT);
        expect(state.tokens.filter((token) => token === rejected)).toHaveLength(
          1,
        );
        expect(state.tokens.at(-1)).not.toBe("");
        expect(notices()).toHaveLength(0);
      },
      5 * WAIT.timeout + TEST_SETUP_MS,
    );
  }
});

/** What a token of `cyclingTransport` returns: which mock page, and the next token. */
interface TokenReply {
  page: number;
  next: string;
}

/**
 * Serves a chain of three pages (50, 50 and 1 sandboxes) with continuation
 * tokens that the test chooses, as a server that repeats a token on a
 * successful response. `state.replies` maps each token to the page it reads
 * and the next token it returns; an empty `next` ends the list. While
 * `state.failToken` is set, a request with that token fails with
 * `Unavailable`.
 */
function cyclingTransport(replies: Record<string, TokenReply>) {
  const mock = createMockTransport({ extraSandboxes: 98 });
  const state = {
    tokens: [] as string[],
    replies,
    failToken: null as string | null,
  };
  // The mock token that starts each page, learned while the pages load in order.
  const mockTokens = [""];
  const transport: Transport = {
    ...mock,
    async unary(m, signal, timeout, header, input, contextValues) {
      if (m.name !== "ListSandboxes") {
        return mock.unary(m, signal, timeout, header, input, contextValues);
      }
      const request = input as typeof input & { pageToken: string };
      state.tokens.push(request.pageToken);
      if (request.pageToken === state.failToken) {
        throw new ConnectError("the page failed", Code.Unavailable);
      }
      const reply = state.replies[request.pageToken];
      if (reply === undefined) {
        throw new ConnectError("unknown page token", Code.InvalidArgument);
      }
      const response = await mock.unary(
        m,
        signal,
        timeout,
        header,
        {
          ...request,
          pageToken: mockTokens[reply.page] ?? "",
        },
        contextValues,
      );
      const message = response.message as ListSandboxesResponse;
      mockTokens[reply.page + 1] = message.nextPageToken;
      message.nextPageToken = reply.next;
      return response;
    },
  };
  return { transport, state };
}

/** Clicks Show more once the button is on the page. */
async function clickShowMore() {
  const more = await screen.findByRole("button", { name: "Show more" }, WAIT);
  await act(async () => {
    fireEvent.click(more);
  });
}

describe("sandboxes page when a successful page repeats a used token", () => {
  const cycles: Array<{
    name: string;
    replies: Record<string, TokenReply>;
    shows: number;
    requests: string[];
    extraClicks: number;
  }> = [
    {
      name: "A to A",
      replies: {
        "": { page: 0, next: "A" },
        A: { page: 1, next: "A" },
      },
      shows: 100,
      requests: ["", "A"],
      // The second page already repeats A.
      extraClicks: 0,
    },
    {
      name: "A to B to A",
      replies: {
        "": { page: 0, next: "A" },
        A: { page: 1, next: "B" },
        B: { page: 2, next: "A" },
      },
      shows: 101,
      requests: ["", "A", "B"],
      // B is new, so Show more stays until the page that returns A.
      extraClicks: 1,
    },
  ];

  for (const cycle of cycles) {
    test(
      `stops on ${cycle.name} and restarts from the first page on Try again`,
      async () => {
        const { transport, state } = cyclingTransport(cycle.replies);
        renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
        await clickShowMore();
        await waitFor(() => expect(state.tokens).toHaveLength(2), WAIT);
        if (cycle.extraClicks > 0) {
          await waitFor(() => expect(rows()).toHaveLength(100), WAIT);
          expect(notices()).toHaveLength(0);
          await clickShowMore();
        }
        await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
        expect(state.tokens).toEqual(cycle.requests);
        // Each received row shows once, and the used token is not offered.
        expect(rows()).toHaveLength(cycle.shows);
        expect(new Set([...rows()].map((row) => row.textContent)).size).toBe(
          cycle.shows,
        );
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

        // Paging ended without a valid last page, so a search stays partial.
        await searchWithoutMatch();
        expectPartialSearch();
        await search("");

        // Neither a refetch trigger nor time replays the cycle.
        await act(async () => {
          window.dispatchEvent(new Event("focus"));
          window.dispatchEvent(new Event("online"));
        });
        await new Promise((resolve) => setTimeout(resolve, 100));
        expect(state.tokens).toEqual(cycle.requests);

        // The server now returns a valid chain.
        state.replies = {
          "": { page: 0, next: "C" },
          C: { page: 1, next: "" },
        };
        await act(async () => {
          fireEvent.click(screen.getByRole("button", { name: "Try again" }));
        });
        await waitFor(() => expect(notices()).toHaveLength(0), WAIT);
        expect(state.tokens.slice(cycle.requests.length)).toEqual(["", "C"]);
        expect(rows()).toHaveLength(100);
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      },
      6 * WAIT.timeout + TEST_SETUP_MS,
    );
  }

  test(
    "still repeats a cycle that survives Try again without sending a used token twice in one chain",
    async () => {
      const { transport, state } = cyclingTransport({
        "": { page: 0, next: "A" },
        A: { page: 1, next: "A" },
      });
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
      await clickShowMore();
      await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await waitFor(() => expect(state.tokens).toHaveLength(4), WAIT);
      await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
      expect(state.tokens).toEqual(["", "A", "", "A"]);
      expect(rows()).toHaveLength(100);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "counts each sandbox once when a continuation repeats its page",
    async () => {
      // The mock has 3 live sandboxes and one ended sandbox; 48 extras make a
      // first page of 50 sandboxes with 2 vCPUs each, ending in continuation A.
      const mock = createMockTransport({ extraSandboxes: 48 });
      const state = {
        tokens: [] as string[],
        firstPage: [] as Sandbox[],
        repeated: false,
      };
      const transport: Transport = {
        ...mock,
        async unary(m, signal, timeout, header, input, contextValues) {
          if (m.name !== "ListSandboxes") {
            return mock.unary(m, signal, timeout, header, input, contextValues);
          }
          const request = input as typeof input & { pageToken: string };
          state.tokens.push(request.pageToken);
          if (request.pageToken !== "" && request.pageToken !== "A") {
            throw new ConnectError("unknown page token", Code.InvalidArgument);
          }
          // Both tokens read the same mock first page; the response override
          // makes A repeat the first page and its continuation.
          const response = await mock.unary(
            m,
            signal,
            timeout,
            header,
            { ...request, pageToken: "" },
            contextValues,
          );
          const message = response.message as ListSandboxesResponse;
          if (request.pageToken === "") {
            if (state.repeated) {
              // Try again restarts from the first page, which now ends the list.
              message.sandboxes = state.firstPage;
              message.nextPageToken = "";
            } else {
              for (const sandbox of message.sandboxes) {
                sandbox.state = SandboxState.RUNNING;
              }
              state.firstPage = message.sandboxes;
              message.nextPageToken = "A";
            }
          } else {
            // The response for A repeats the first page and the same token.
            state.repeated = true;
            message.sandboxes = state.firstPage;
            message.nextPageToken = "A";
          }
          return response;
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
      await screen.findByRole("button", { name: "Show more" }, WAIT);
      expect(rows()).toHaveLength(50);
      expect(screen.getByText("100 vCPU")).toBeTruthy();

      await clickShowMore();
      await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
      expect(state.tokens).toEqual(["", "A"]);
      expect(
        screen
          .getByText("Counts include only the sandboxes loaded so far.")
          .getAttribute("role"),
      ).toBe("status");
      expect(rows()).toHaveLength(50);
      expect(new Set([...rows()].map((row) => row.textContent)).size).toBe(50);
      expect(screen.getByText("100 vCPU")).toBeTruthy();
      expect(screen.queryByText("200 vCPU")).toBeNull();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await waitFor(() => expect(notices()).toHaveLength(0), WAIT);
      expect(state.tokens).toEqual(["", "A", ""]);
      expect(rows()).toHaveLength(50);
      expect(screen.getByText("100 vCPU")).toBeTruthy();
      expect(
        screen.queryByText("Counts include only the sandboxes loaded so far."),
      ).toBeNull();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );
  test(
    "retries a transient failure with the same token and ends on an empty final token",
    async () => {
      const { transport, state } = cyclingTransport({
        "": { page: 0, next: "A" },
        A: { page: 1, next: "B" },
        B: { page: 2, next: "" },
      });
      state.failToken = "A";
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
      await clickShowMore();
      await waitFor(() => expect(notices()).toHaveLength(1), WAIT);
      expect(state.tokens).toEqual(["", "A"]);
      expect(rows()).toHaveLength(50);

      state.failToken = null;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await waitFor(() => expect(rows()).toHaveLength(100), WAIT);
      expect(state.tokens).toEqual(["", "A", "A"]);
      expect(notices()).toHaveLength(0);

      await clickShowMore();
      await waitFor(() => expect(rows()).toHaveLength(101), WAIT);
      expect(state.tokens).toEqual(["", "A", "A", "B"]);
      expect(notices()).toHaveLength(0);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );
});

/**
 * Serves one sandbox per ListSandboxes page with continuation token `A`. The
 * token fails with `invalid_argument` in the "rejected" mode, or serves a
 * second sandbox and repeats `A` in the "repeated" mode. A restart from the
 * first page returns the complete list.
 */
function incompleteListTransport(mode: "rejected" | "repeated") {
  const mock = createMockTransport();
  const state = { tokens: [] as string[] };
  let mockToken = "";
  const transport: Transport = {
    ...mock,
    async unary(m, signal, timeout, header, input, contextValues) {
      if (m.name !== "ListSandboxes") {
        return mock.unary(m, signal, timeout, header, input, contextValues);
      }
      const send = (request: typeof input) =>
        mock.unary(m, signal, timeout, header, request, contextValues);
      const request = input as typeof input & { pageToken: string };
      state.tokens.push(request.pageToken);
      if (request.pageToken === "") {
        // A second first-page request is the restart from Try again.
        const restarted = state.tokens.length > 1;
        const response = await send({
          ...request,
          pageSize: restarted ? 50 : 1,
          pageToken: "",
        });
        const message = response.message as ListSandboxesResponse;
        if (restarted) {
          message.nextPageToken = "";
          return response;
        }
        mockToken = message.nextPageToken;
        message.nextPageToken = "A";
        return response;
      }
      if (request.pageToken !== "A") {
        throw new ConnectError("unknown page token", Code.InvalidArgument);
      }
      if (mode === "rejected") {
        throw new ConnectError("invalid page token", Code.InvalidArgument);
      }
      const response = await send({
        ...request,
        pageSize: 1,
        pageToken: mockToken,
      });
      const message = response.message as ListSandboxesResponse;
      message.nextPageToken = "A";
      return response;
    },
  };
  return { transport, state };
}

describe("sandboxes page incomplete-list notice after a rejected or repeated token", () => {
  const incomplete = "Some sandboxes are not shown yet.";

  for (const mode of ["rejected", "repeated"] as const) {
    test(
      `keeps the loaded rows and explains the incomplete list after a ${mode} token without a search`,
      async () => {
        const { transport, state } = incompleteListTransport(mode);
        renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
        const more = await screen.findByRole(
          "button",
          { name: "Show more" },
          WAIT,
        );
        expect(rows()).toHaveLength(1);
        expect(screen.queryByText(incomplete)).toBeNull();
        await act(async () => {
          fireEvent.click(more);
        });
        const loaded = mode === "rejected" ? 1 : 2;
        await waitFor(() => {
          expect(screen.getByText(incomplete)).toBeTruthy();
          expect(rows()).toHaveLength(loaded);
        }, WAIT);
        expect(notices()).toHaveLength(1);
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

        // The search partial notice already appeared; the incomplete-list
        // notice is visible with or without a search term.
        await search("test-");
        expect(
          screen.getByText(
            "The search is partial. It covers only the sandboxes loaded so far.",
          ),
        ).toBeTruthy();
        expect(screen.getByText(incomplete)).toBeTruthy();
        await search("");
        expect(screen.getByText(incomplete)).toBeTruthy();

        // A successful restart clears the incomplete-list notice.
        await act(async () => {
          fireEvent.click(screen.getByRole("button", { name: "Try again" }));
        });
        await waitFor(
          () => expect(screen.queryByText(incomplete)).toBeNull(),
          WAIT,
        );
        expect(rows()).toHaveLength(3);
        expect(state.tokens).toEqual(["", "A", ""]);
        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      },
      3 * WAIT.timeout + TEST_SETUP_MS,
    );
  }
});
