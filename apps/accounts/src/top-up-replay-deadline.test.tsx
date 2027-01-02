// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  CreateTopUpRequestSchema,
  CreateTopUpResponseSchema,
  type CreateTopUpRequest,
  TopUpReplayRejectionReason,
  TopUpReplayRejectionSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createApiTransport } from "./api.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderApp, settle, TEST_CONFIG } from "./testing/render.tsx";

const DAY_MS = 24 * 60 * 60 * 1000;
const EXPIRED = /The safe retry period has ended/;
const UNAVAILABLE = /This top-up can no longer be retried/;

const realFetch = globalThis.fetch;
const realDateNow = Date.now;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
  Date.now = realDateNow;
});

/**
 * Renders the app with `CreateTopUp` sent by the app's own transport, and all
 * other calls served by the fake API. The first request fails with an unknown
 * outcome. `holdToken()` keeps the next access token until `release()`.
 */
function renderWithAppTopUpTransport({
  replayUnavailable = false,
}: { replayUnavailable?: boolean } = {}) {
  const sent: CreateTopUpRequest[] = [];
  globalThis.fetch = (async (
    input: RequestInfo | URL,
    init?: RequestInit,
  ): Promise<Response> => {
    const request = new Request(input, init);
    sent.push(
      fromBinary(
        CreateTopUpRequestSchema,
        new Uint8Array(await request.arrayBuffer()),
      ),
    );
    if (sent.length === 1) throw new TypeError("Failed to fetch");
    if (replayUnavailable && sent.at(-1)!.replayOnly) {
      return replayNotAvailableResponse();
    }
    const body = toBinary(
      CreateTopUpResponseSchema,
      create(CreateTopUpResponseSchema),
    );
    return new Response(body.slice().buffer as ArrayBuffer, {
      headers: { "content-type": "application/proto" },
    });
  }) as typeof fetch;

  let held: Promise<void> | undefined;
  let release = () => {};
  const appTransport = createApiTransport(TEST_CONFIG.apiOrigin, async () => {
    await held;
    return "token";
  });

  const api = createFakeApi();
  api.userId = OWNER;
  const fakeUnary = api.transport.unary.bind(api.transport);
  const appUnary = appTransport.unary.bind(appTransport);
  api.transport.unary = (method, ...args) =>
    method.name === "CreateTopUp"
      ? appUnary(method, ...args)
      : fakeUnary(method, ...args);
  renderApp(`/billing/${ACCOUNT_ID}`, { api });

  return {
    sent,
    holdToken() {
      held = new Promise<void>((resolve) => {
        release = resolve;
      });
    },
    async releaseToken() {
      await act(async () => release());
      await settle(60);
    },
  };
}

/** The answer of accounts-api to a retry that it has nothing to replay for. */
function replayNotAvailableResponse(): Response {
  const detail = toBinary(
    TopUpReplayRejectionSchema,
    create(TopUpReplayRejectionSchema, {
      reason: TopUpReplayRejectionReason.NOT_AVAILABLE,
    }),
  );
  return Response.json(
    {
      code: "not_found",
      message: "there is no top-up to replay",
      details: [
        {
          type: TopUpReplayRejectionSchema.typeName,
          value: btoa(String.fromCharCode(...detail)).replace(/=+$/, ""),
        },
      ],
    },
    { status: 404 },
  );
}

/** Moves the wall clock; the expiry timer does not fire, as after a jump. */
function jumpTo(time: number) {
  const offset = time - realDateNow();
  Date.now = () => realDateNow() + offset;
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

const dialog = () => screen.getByRole("dialog");
const button = (name: string) => within(dialog()).getByRole("button", { name });

/** Submits a top-up whose outcome stays unknown and returns its start time. */
async function submitUnresolvedTopUp() {
  const open = await screen.findByRole("button", { name: "Top up" });
  // The button stays disabled until the subscription is loaded.
  await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
  await click(open);
  const submittedAt = realDateNow();
  await click(button("Top up"));
  expect(within(dialog()).getByRole("alert")).toBeTruthy();
  return submittedAt;
}

describe("top-up retry at the end of the replay window", () => {
  test("does not send a retry whose token arrives after the window, and allows another top-up", async () => {
    const app = renderWithAppTopUpTransport();
    const submittedAt = await submitUnresolvedTopUp();

    jumpTo(submittedAt + DAY_MS - 5_000);
    app.holdToken();
    await click(button("Retry top-up"));
    jumpTo(submittedAt + DAY_MS + 3_000);
    await app.releaseToken();

    expect(app.sent).toHaveLength(1);
    expect(within(dialog()).getByText(EXPIRED)).toBeTruthy();
    expect(within(dialog()).queryByRole("alert")).toBeNull();
    expect(
      within(dialog()).queryByRole("button", { name: "Retry top-up" }),
    ).toBeNull();
    expect(screen.queryByText("The top-up was rejected.")).toBeNull();

    await click(button("Make another top-up"));
    await click(button("Top up"));
    expect(app.sent).toHaveLength(2);
    expect(app.sent[1]!.idempotencyKey).not.toBe(app.sent[0]!.idempotencyKey);
  });

  test("sends a retry whose token arrives inside the window with the original key", async () => {
    const app = renderWithAppTopUpTransport();
    const submittedAt = await submitUnresolvedTopUp();

    jumpTo(submittedAt + DAY_MS - 10_000);
    app.holdToken();
    await click(button("Retry top-up"));
    await app.releaseToken();

    expect(app.sent).toHaveLength(2);
    expect(app.sent[1]!.idempotencyKey).toBe(app.sent[0]!.idempotencyKey);
    expect(app.sent[1]!.amountUsdMicros).toBe(app.sent[0]!.amountUsdMicros);
    expect(app.sent[0]!.replayOnly).toBe(false);
    expect(app.sent[1]!.replayOnly).toBe(true);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  test("keeps the retry closed after a wall-clock correction, also after reopening", async () => {
    const app = renderWithAppTopUpTransport();
    const submittedAt = await submitUnresolvedTopUp();

    await click(button("Cancel"));
    expect(screen.queryByRole("dialog")).toBeNull();

    // The wall clock moves past the cutoff while the monotonic clock stays
    // inside the window.
    jumpTo(submittedAt + DAY_MS + 60_000);
    await click(screen.getByRole("button", { name: "Top up" }));
    expect(within(dialog()).getByText(EXPIRED)).toBeTruthy();
    expect(
      within(dialog()).queryByRole("button", { name: "Retry top-up" }),
    ).toBeNull();
    expect(app.sent).toHaveLength(1);

    await click(button("Cancel"));
    jumpTo(submittedAt + 60_000);
    await click(screen.getByRole("button", { name: "Top up" }));
    expect(within(dialog()).getByText(EXPIRED)).toBeTruthy();
    expect(
      within(dialog()).queryByRole("button", { name: "Retry top-up" }),
    ).toBeNull();
    expect(app.sent).toHaveLength(1);
  });

  test("closes the retry when the service has nothing to replay, also after reopening", async () => {
    const app = renderWithAppTopUpTransport({ replayUnavailable: true });
    await submitUnresolvedTopUp();

    await click(button("Retry top-up"));

    const expectClosed = () => {
      expect(within(dialog()).getByText(UNAVAILABLE)).toBeTruthy();
      expect(within(dialog()).queryByRole("alert")).toBeNull();
      expect(
        within(dialog()).queryByRole("button", { name: "Retry top-up" }),
      ).toBeNull();
      expect(screen.queryByText("The top-up was rejected.")).toBeNull();
    };
    expectClosed();
    await click(button("Cancel"));
    await click(screen.getByRole("button", { name: "Top up" }));
    expectClosed();
    expect(app.sent).toHaveLength(2);

    await click(button("Make another top-up"));
    await click(button("Top up"));
    expect(app.sent).toHaveLength(3);
    expect(app.sent[2]!.replayOnly).toBe(false);
    expect(app.sent[2]!.idempotencyKey).not.toBe(app.sent[0]!.idempotencyKey);
  });
});
