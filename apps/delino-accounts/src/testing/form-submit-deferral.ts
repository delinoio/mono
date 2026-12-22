// SPDX-License-Identifier: Apache-2.0
import type { ConnectError } from "@connectrpc/connect";
import type { FakeApi } from "./fake-api.ts";

/**
 * Holds one call of a fake API method until the test releases it, so a test
 * can close and reopen a dialog while its request is still in flight. Unlike
 * `FakeApi.gates`, a deferral holds only the next call of the method; later
 * calls run at once.
 */
export interface FormSubmitDeferral {
  /** Lets the held call run and succeed. */
  release(): void;
  /** Fails the held call with `error`. */
  fail(error: ConnectError): void;
}

const deferrals = new WeakMap<FakeApi, Map<string, Promise<void>[]>>();

/** Holds the next call of `method` of `api`; deferrals queue in call order. */
export function deferNextCall(
  api: FakeApi,
  method: string,
): FormSubmitDeferral {
  let release!: () => void;
  let fail!: (error: ConnectError) => void;
  const promise = new Promise<void>((resolve, reject) => {
    release = resolve;
    fail = reject;
  });
  // The handler awaits the promise when a call takes it; keep a rejection
  // that arrives before then from being reported as unhandled.
  promise.catch(() => undefined);
  const queues = deferrals.get(api) ?? new Map<string, Promise<void>[]>();
  deferrals.set(api, queues);
  const queue = queues.get(method) ?? [];
  queue.push(promise);
  queues.set(method, queue);
  return { release, fail };
}

/**
 * Records every deferral that a test creates, so that an after-each hook can
 * settle the calls that a failed assertion left held.
 */
export function createDeferralRegistry() {
  const held: FormSubmitDeferral[] = [];
  return {
    deferNextCall(api: FakeApi, method: string): FormSubmitDeferral {
      const deferral = deferNextCall(api, method);
      held.push(deferral);
      return deferral;
    },
    /** Releases all deferrals; a deferral that is already settled ignores it. */
    releaseAll(): void {
      for (const deferral of held.splice(0)) deferral.release();
    },
  };
}

/**
 * Called by a fake API handler for `method`: waits while a deferral holds
 * this call and returns at once when none does.
 */
export async function awaitDeferredCall(
  api: FakeApi,
  method: string,
): Promise<void> {
  const next = deferrals.get(api)?.get(method)?.shift();
  if (next !== undefined) await next;
}

const replyDeferrals = new WeakMap<
  FakeApi,
  Map<string, ((reply: unknown) => Promise<void>)[]>
>();

/**
 * Holds only the delivery of the next reply of `method`: the handler builds
 * the reply at once, so it keeps the server data of that moment however the
 * fake state changes before `release`. `captured` resolves with that reply.
 * Only handlers that call `deliverReply` honor it.
 */
export function deferNextReply<T>(api: FakeApi, method: string) {
  let release!: () => void;
  let capture!: (reply: T) => void;
  const delivery = new Promise<void>((resolve) => {
    release = resolve;
  });
  const captured = new Promise<T>((resolve) => {
    capture = resolve;
  });
  const queues =
    replyDeferrals.get(api) ??
    new Map<string, ((reply: unknown) => Promise<void>)[]>();
  replyDeferrals.set(api, queues);
  const queue = queues.get(method) ?? [];
  queue.push((reply) => {
    capture(reply as T);
    return delivery;
  });
  queues.set(method, queue);
  return { release, captured };
}

/**
 * Called by a fake API handler with the reply it built for `method`: returns
 * it at once unless a deferral holds its delivery.
 */
export async function deliverReply<T>(
  api: FakeApi,
  method: string,
  reply: T,
): Promise<T> {
  await replyDeferrals.get(api)?.get(method)?.shift()?.(reply);
  return reply;
}
