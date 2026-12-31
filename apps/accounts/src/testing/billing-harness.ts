// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, rs } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import type { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { ACCOUNT_ID, createFakeApi } from "./fake-api.ts";
import { renderApp, settle } from "./render.tsx";

export const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;

export async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

export async function type(element: Element, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

export async function openTab(name: string) {
  const nav = await screen.findByRole("navigation", {
    name: "Billing account sections",
  });
  await click(await within(nav).findByRole("link", { name }));
}

/** Renders the account page as `userId` and waits for it. */
export async function renderAccount(
  userId: string | undefined = undefined,
  options: Parameters<typeof renderApp>[1] = {},
) {
  const api = options.api ?? createFakeApi();
  if (userId !== undefined) api.userId = userId;
  const result = renderApp(ACCOUNT_PATH, { ...options, api });
  await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
  await settle();
  return result;
}

export function calls(api: ReturnType<typeof createFakeApi>, method: string) {
  return api.calls.filter((c) => c.method === method).map((c) => c.request);
}

// Releases of the gates that tests hold with holdAcceptance. The file-level
// afterEach settles every gate that is still held, so a fake RPC that already
// reached its gate does not stay pending when a test exits early.
const heldGateReleases = new Set<() => void>();

// Creates a gate that a fake RPC awaits. resolve is idempotent: a test can
// release the gate at the moment that fixes its response order, and the
// teardown releases it again without effect.
export function holdAcceptance() {
  let resolve!: () => void;
  const promise = new Promise<void>((release) => {
    resolve = release;
  });
  heldGateReleases.add(resolve);
  return { promise, resolve };
}

export function setMemberRole(
  api: ReturnType<typeof createFakeApi>,
  userId: string,
  role: BillingAccountRole,
) {
  const member = api.accounts
    .get(ACCOUNT_ID)
    ?.members.find((m) => m.userId === userId);
  if (member === undefined) throw new Error("member missing");
  member.role = role;
}

export async function refetchOnVisibilityChange() {
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await settle();
}

export async function changeRoleAndRefetch(
  api: ReturnType<typeof createFakeApi>,
  userId: string,
  role: BillingAccountRole,
) {
  setMemberRole(api, userId, role);
  await refetchOnVisibilityChange();
}

/** The continuation tokens that the requests of a method sent, in order. */
export function pageTokens(
  api: ReturnType<typeof createFakeApi>,
  method: string,
) {
  return calls(api, method).map((request) => request.pageToken);
}

/** Triggers the refetch of every stale query, like a return to the tab. */
export async function refocus() {
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await settle(60);
}

/** The notice text of a ResourceExhausted failure. */
export const BUSY = "Too many requests. Wait a moment and try again.";
export const BACKGROUND_FAILURE = new ConnectError(
  "busy",
  Code.ResourceExhausted,
);

export function setupBillingTest() {
  beforeEach(() => {
    window.sessionStorage.clear();
    window.localStorage.clear();
  });

  afterEach(() => {
    cleanup();
    rs.useRealTimers();
    for (const release of heldGateReleases) release();
    heldGateReleases.clear();
  });
}
