// SPDX-License-Identifier: Apache-2.0
import { fromBinary } from "@bufbuild/protobuf";
import {
  CreateTopUpRequestSchema,
  type CreateTopUpRequest,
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

const realFetch = globalThis.fetch;
const realDateNow = Date.now;
// A single wall-clock reading makes every submission in the test show the same
// second in the review list.
const frozenNow = 1_793_404_800_000;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
  Date.now = realDateNow;
});

/** Sends every CreateTopUp through the app transport and fails it as unknown. */
function renderWithFailingTopUp() {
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
    throw new TypeError("Failed to fetch");
  }) as typeof fetch;

  const appTransport = createApiTransport(
    TEST_CONFIG.apiOrigin,
    async () => "token",
  );
  const api = createFakeApi();
  api.userId = OWNER;
  const fakeUnary = api.transport.unary.bind(api.transport);
  const appUnary = appTransport.unary.bind(appTransport);
  api.transport.unary = (method, ...args) =>
    method.name === "CreateTopUp"
      ? appUnary(method, ...args)
      : fakeUnary(method, ...args);
  renderApp(`/billing/${ACCOUNT_ID}`, { api });
  return { sent };
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

const dialog = () => screen.getByRole("dialog");

describe("reviewing same-amount top-ups submitted within a second", () => {
  test("labels each unresolved attempt with a distinct visible and accessible reference", async () => {
    const { sent } = renderWithFailingTopUp();
    const open = await screen.findByRole("button", { name: "Top up" });
    // The button stays disabled until the subscription is loaded.
    await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
    Date.now = () => frozenNow;
    await click(open);
    for (let index = 0; index < 3; index++) {
      if (index > 0) {
        await click(
          within(dialog()).getByRole("button", { name: "Make another top-up" }),
        );
      }
      await click(within(dialog()).getByRole("button", { name: "Top up" }));
    }
    expect(sent).toHaveLength(3);
    expect(
      new Set(sent.map(({ amountUsdMicros }) => amountUsdMicros)).size,
    ).toBe(1);
    expect(new Set(sent.map(({ idempotencyKey }) => idempotencyKey)).size).toBe(
      3,
    );

    const reviews = within(dialog()).getAllByRole("button", {
      name: /^Review 25,000 credits top-up from /,
    });
    expect(reviews).toHaveLength(2);
    const labels = reviews.map((button) => button.textContent ?? "");
    expect(new Set(labels).size).toBe(2);
    const references = [sent[0]!, sent[1]!].map(({ idempotencyKey }) =>
      idempotencyKey.slice(-8).toUpperCase(),
    );
    expect(reviews[0]!.textContent).toContain(references[0]!);
    expect(reviews[1]!.textContent).toContain(references[1]!);
    expect(reviews[0]!.textContent).not.toContain(references[1]!);
    // Without the reference the two labels would be identical.
    const unlabeled = labels.map((label, index) =>
      label.replace(references[index]!, ""),
    );
    expect(unlabeled[0]).toBe(unlabeled[1]);

    for (const [index, reference] of references.entries()) {
      const button = within(dialog()).getByRole("button", {
        name: new RegExp(`\\(reference ${reference}\\)$`),
      });
      expect(button.tagName).toBe("BUTTON");
      expect(button.getAttribute("type")).toBe("button");
      // A native enabled button keeps its keyboard activation.
      expect((button as HTMLButtonElement).disabled).toBe(false);
      expect((button as HTMLButtonElement).tabIndex).toBeGreaterThanOrEqual(0);
      await act(async () => button.focus());
      expect(document.activeElement).toBe(button);
      // A browser activates a focused native button on Enter or Space.
      await click(button as HTMLElement);
      await click(
        within(dialog()).getByRole("button", { name: "Retry top-up" }),
      );
      expect(sent.at(-1)!.replayOnly).toBe(true);
      expect(sent.at(-1)!.idempotencyKey).toBe(sent[index]!.idempotencyKey);
      expect(
        within(dialog()).queryByRole("button", { name: new RegExp(reference) }),
      ).toBeNull();
    }
    expect(window.location.pathname).toBe(`/billing/${ACCOUNT_ID}`);
  });
});
