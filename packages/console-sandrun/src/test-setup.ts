// SPDX-License-Identifier: Apache-2.0
/**
 * Workarounds for memory leaks in the rstest DOM test runtime.
 *
 * Without them, `console.test.tsx` keeps the state of every finished test
 * (detached DOM, React trees, query clients and mock API state) until the
 * whole file ends, and the worker runs out of its 4 GB heap after a few
 * hundred tests.
 *
 * Scope: only the sandrun console rstest run (`setupFiles` in
 * `rstest.config.ts`). Each workaround below states when to remove it. After
 * a removal, check that the heap that `rstest run --logHeapUsage` reports
 * stays flat across `console.test.tsx`.
 */
import { afterEach } from "@rstest/core";
import { configure } from "@testing-library/react";
import { promisify } from "node:util";

/*
 * Timer tracking leak.
 *
 * Why: `@rstest/core` 0.12.6 (and 1.0.0-beta.1) replaces the timer globals
 * of each happy-dom or jsdom test file with wrappers that record every timer
 * in a `pending` map, so that it can clear the timers that remain when the
 * file ends (`installTimerTracking` in its `dist`). It never removes a timer
 * from that map when the timer fires or is cleared, and each Node timer
 * object keeps its callback and arguments.
 *
 * What: wrap the tracked `setTimeout`, `setInterval` and `setImmediate` so
 * that the timer object only holds a small trampoline. The trampoline drops
 * the callback and its arguments when a one-shot timer fires or when any
 * timer is cleared through its timer object. Timer order, delays, return
 * values, `clearTimeout` and `util.promisify` behave as before, and rstest
 * still clears the pending timers at the end of the file. Only the Node-only
 * `refresh()` of a one-shot timer that already fired changes: it no longer
 * runs the released callback again; browser code and the console tests do
 * not use it. Fake timers that a test installs replace these wrappers until
 * the test restores the real timers.
 *
 * Removal: delete this part when the `@rstest/core` version in
 * `package.json` removes fired and cleared timers from its timer tracking.
 */

type TimerCallback = (...args: unknown[]) => void;
type ScheduleTimer = (callback: TimerCallback, ...rest: unknown[]) => unknown;
type ClearTimer = (timer: unknown) => void;
type TimerKey = "setTimeout" | "setInterval" | "setImmediate";
type ClearKey = "clearTimeout" | "clearInterval" | "clearImmediate";

/** Releases the callback of a timer that has not fired or been cleared. */
const releases = new WeakMap<object, () => void>();

function replaceGlobal(key: TimerKey | ClearKey, value: unknown) {
  Object.defineProperty(globalThis, key, {
    configurable: true,
    writable: true,
    value,
  });
}

function wrapSchedule(key: TimerKey, repeats: boolean, delayed: boolean) {
  const tracked = globalThis[key] as unknown as ScheduleTimer;
  const wrapped = (callback: unknown, ...rest: unknown[]) => {
    if (typeof callback !== "function") {
      // Keep the runtime's own error for an invalid callback.
      return tracked(callback as TimerCallback, ...rest);
    }
    const [delay, ...args] = delayed ? rest : [undefined, ...rest];
    let held: { callback: TimerCallback; args: unknown[] } | undefined = {
      callback: callback as TimerCallback,
      args,
    };
    const release = () => {
      held = undefined;
    };
    const timer = tracked(
      function (this: unknown) {
        const current = held;
        if (current === undefined) return;
        if (!repeats) release();
        current.callback.apply(this, current.args);
      },
      ...(delayed ? [delay] : []),
    );
    if (typeof timer === "object" && timer !== null) {
      releases.set(timer, release);
    }
    return timer;
  };
  // Keep `util.promisify(setTimeout)` and `util.promisify(setImmediate)`.
  const custom = Object.getOwnPropertyDescriptor(tracked, promisify.custom);
  if (custom !== undefined) {
    Object.defineProperty(wrapped, promisify.custom, custom);
  }
  replaceGlobal(key, wrapped);
}

function wrapClear(key: ClearKey) {
  const tracked = globalThis[key] as unknown as ClearTimer;
  replaceGlobal(key, (timer: unknown) => {
    if (typeof timer === "object" && timer !== null) {
      releases.get(timer)?.();
      releases.delete(timer);
    }
    tracked(timer);
  });
}

wrapSchedule("setTimeout", false, true);
wrapSchedule("setInterval", true, true);
wrapSchedule("setImmediate", false, false);
wrapClear("clearTimeout");
wrapClear("clearInterval");
wrapClear("clearImmediate");

/*
 * React `act` message port leak.
 *
 * Why: `await act(async () => ...)` in React 19 queues its follow-up work
 * with `setImmediate` from `module.require("timers")`. The rstest bundle
 * gives React a module object without `require`, so React falls back to a
 * new `MessageChannel` for each queued task and sets `port1.onmessage`
 * without closing the channel. Node keeps a message port with a message
 * handler alive as a GC root until it is closed, and the handler keeps the
 * `act` callback, and through it the test's elements and render, reachable.
 *
 * What: record the channels that a test creates and close their ports after
 * the test. A test has awaited its `act` calls when it ends, so no queued
 * message is lost; channels keep their normal behavior while the test runs.
 *
 * Removal: delete this part when React's `act` no longer leaves message
 * ports open in rstest (for example, when it reaches `setImmediate` in the
 * rstest bundle), or when the console tests no longer use `act`.
 */

const NativeMessageChannel = globalThis.MessageChannel;
const openChannels = new Set<MessageChannel>();

globalThis.MessageChannel = class TrackedMessageChannel extends (
  NativeMessageChannel
) {
  constructor() {
    super();
    openChannels.add(this);
  }
};

afterEach(() => {
  for (const channel of openChannels) {
    channel.port1.close();
    channel.port2.close();
  }
  openChannels.clear();
});

configure({
  // `findBy*` and `waitFor` give up after 1 s by default. The nightly
  // workflow starves test workers of CPU (a first render that takes 0.3 s
  // alone took 4 s), so a query on data that arrives after a few event-loop
  // turns could time out although the page works. Stay below `testTimeout`
  // in `rstest.config.ts` so that a real failure still reports the DOM.
  asyncUtilTimeout: 10_000,
  // The UI SDK writes delayed announcements into a hidden live region after
  // Testing Library cleanup. Ignore it in this suite's text queries. Remove
  // this setting when the UI SDK clears or cancels announcements at teardown.
  defaultIgnore:
    "script, style, [data-ui-sdk-announcer], [data-ui-sdk-announcer] *",
});
