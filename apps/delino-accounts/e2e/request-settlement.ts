// SPDX-License-Identifier: Apache-2.0
import type { Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN } from "./fixture-session.ts";

/**
 * Longest app timer that the waits below cover. Longer timers, such as the
 * query cache and toast timers, stay outside them.
 */
const MAX_FOLLOW_UP_DELAY_MS = 2_000;

interface FixtureRequests {
  sent(procedure: string): number;
  handled(procedure: string): boolean;
  idle(): boolean;
}

/**
 * Records in the page when the app has finished with its API requests. Call it
 * before `app.open`.
 *
 * A route handler and `waitForResponse` only know that the transport has an
 * answer. The app processes it later, so a check that waits for them can pass
 * before the app does anything wrong. A request settles here when its `fetch`
 * rejects, which includes an abort, or when the app has read the body. The
 * pending app timers are recorded too, so a delayed follow-up is not missed.
 */
export async function trackFixtureRequests(
  browser: Browser,
  appOrigin: string,
) {
  await browser.addInitScript(
    ({ appOrigin, apiOrigin, maxDelay }) => {
      if (location.origin !== appOrigin) return;

      const timers = new Set<unknown>();
      const schedule = window.setTimeout.bind(window);
      const cancel = window.clearTimeout.bind(window);
      window.setTimeout = ((
        handler: TimerHandler,
        delay?: number,
        ...args: unknown[]
      ) => {
        if (typeof handler !== "function" || (delay ?? 0) > maxDelay) {
          return schedule(handler, delay, ...args);
        }
        const id: unknown = schedule(() => {
          timers.delete(id);
          handler(...args);
        }, delay);
        timers.add(id);
        return id;
      }) as typeof window.setTimeout;
      window.clearTimeout = (id) => {
        timers.delete(id);
        cancel(id);
      };

      let pending = 0;
      const requested = new Set<string>();
      // Every `fetch` call per procedure, also the aborted ones.
      const calls = new Map<string, number>();
      // Procedures whose first sent request settled.
      const settled = new Set<string>();
      const fetch = window.fetch.bind(window);
      window.fetch = async (input, init) => {
        const url = new URL(
          input instanceof Request ? input.url : input,
          location.href,
        );
        if (url.origin !== apiOrigin) return fetch(input, init);

        const procedure = url.pathname.split("/").pop()!;
        calls.set(procedure, (calls.get(procedure) ?? 0) + 1);
        // A request that is aborted before `fetch` never reaches the route, as
        // with the first mount of a query under `StrictMode`. It is not the
        // first request.
        const signal =
          init?.signal ?? (input instanceof Request ? input.signal : null);
        const first = !signal?.aborted && !requested.has(procedure);
        if (first) requested.add(procedure);
        pending += 1;
        const settle = () => {
          pending -= 1;
          if (first) settled.add(procedure);
        };
        let response: Response;
        try {
          response = await fetch(input, init);
        } catch (error) {
          settle();
          throw error;
        }
        // The Connect transport reads each unary body once, as bytes for a
        // result and as JSON for an error. The request settles with that read,
        // before the app continues.
        for (const method of ["arrayBuffer", "json"] as const) {
          const read = response[method].bind(response);
          Object.defineProperty(response, method, {
            value: () => read().finally(settle),
          });
        }
        return response;
      };

      (
        window as unknown as { fixtureRequests: FixtureRequests }
      ).fixtureRequests = {
        sent: (procedure) => calls.get(procedure) ?? 0,
        handled: (procedure) => settled.has(procedure) && timers.size === 0,
        idle: () => pending === 0 && timers.size === 0,
      };
    },
    { appOrigin, apiOrigin: API_ORIGIN, maxDelay: MAX_FOLLOW_UP_DELAY_MS },
  );
}

/**
 * Counts the requests of `procedure` that the app passed to `fetch`. A request
 * that the app cancels can be counted here and never reach the route.
 */
export function sentRequests(browser: Browser, procedure: string) {
  return browser.evaluate(
    (procedure) =>
      (
        window as unknown as { fixtureRequests: FixtureRequests }
      ).fixtureRequests.sent(procedure),
    procedure,
  );
}

/** Waits for the rendering turns that follow a response the browser received. */
export function renderingTurns(browser: Browser) {
  return browser.evaluate(
    () =>
      new Promise<null>((resolve) => {
        setTimeout(() => {
          requestAnimationFrame(() =>
            requestAnimationFrame(() => resolve(null)),
          );
        }, 0);
      }),
  );
}

/**
 * Waits until the app has handled the first request of `procedure` that was
 * sent: the request settled, the app timers ran and the rendering turns that
 * follow are done. Other requests can still be pending.
 */
export async function waitForHandledRequest(
  browser: Browser,
  procedure: string,
) {
  await expect
    .poll(() =>
      browser.evaluate(
        (procedure) =>
          (
            window as unknown as { fixtureRequests: FixtureRequests }
          ).fixtureRequests.handled(procedure),
        procedure,
      ),
    )
    .toBe(true);
  await renderingTurns(browser);
}

/**
 * Waits until no API request and no app timer is pending, including those that
 * a follow-up of a handled request started, then for the rendering turns.
 */
export async function waitForIdleRequests(browser: Browser) {
  await expect
    .poll(() =>
      browser.evaluate(() =>
        (
          window as unknown as { fixtureRequests: FixtureRequests }
        ).fixtureRequests.idle(),
      ),
    )
    .toBe(true);
  await renderingTurns(browser);
}
