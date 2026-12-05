// SPDX-License-Identifier: Apache-2.0
import type { Clock } from "../clock.ts";

interface Timer {
  at: number;
  seq: number;
  resolve: () => void;
}

/**
 * A virtual clock for tests. Time moves only when `run` finds every task
 * blocked on a timer; it then jumps to the next timer. Long waits such as
 * 14-minute stream rotations therefore take no real time.
 */
export class VirtualClock implements Clock {
  #now = 0;
  #seq = 0;
  /** Tail of the FIFO that serializes `advance` and `run`. */
  #driverQueue: Promise<unknown> = Promise.resolve();
  readonly #timers: Timer[] = [];
  readonly #wallBase: number;

  constructor(wallBase = Date.UTC(2026, 10, 20, 12, 0, 0)) {
    this.#wallBase = wallBase;
  }

  now(): number {
    return this.#now;
  }

  wallNow(): number {
    return this.#wallBase + this.#now;
  }

  sleep(ms: number, signal?: AbortSignal): Promise<void> {
    return new Promise((resolve, reject) => {
      if (signal?.aborted) {
        reject(signal.reason);
        return;
      }
      const timer: Timer = {
        at: this.#now + Math.max(0, ms),
        seq: this.#seq++,
        resolve: () => {
          signal?.removeEventListener("abort", onAbort);
          resolve();
        },
      };
      const onAbort = () => {
        const i = this.#timers.indexOf(timer);
        if (i >= 0) this.#timers.splice(i, 1);
        reject(signal?.reason);
      };
      signal?.addEventListener("abort", onAbort, { once: true });
      this.#timers.push(timer);
    });
  }

  /** Lets pending promise and I/O callbacks run. */
  async settle(): Promise<void> {
    for (let i = 0; i < 30; i++) {
      await new Promise<void>((resolve) => setImmediate(resolve));
    }
  }

  /**
   * Runs `task` after every earlier `advance` and `run` call has finished.
   * A rejected task releases the queue for the next driver. Only the drivers
   * are serialized: `sleep` stays independent so an active driver can still
   * create and fire timers.
   */
  #enqueue<T>(task: () => Promise<T>): Promise<T> {
    const result = this.#driverQueue.then(task);
    this.#driverQueue = result.catch(() => {});
    return result;
  }

  /**
   * Advances time by `ms` in call order, firing every timer on the way. The
   * target is `ms` after the time at which this call starts, that is, after
   * every earlier `advance` and `run` call has finished.
   */
  advance(ms: number): Promise<void> {
    return this.#enqueue(() => this.#advance(ms));
  }

  async #advance(ms: number): Promise<void> {
    const target = this.#now + ms;
    for (;;) {
      await this.settle();
      const next = this.#earliest();
      if (next === undefined || next.at > target) {
        break;
      }
      this.#fire(next);
    }
    this.#now = Math.max(this.#now, target);
    await this.settle();
  }

  /**
   * Runs until the promise settles, jumping over timers. It fails when the
   * promise stays pending without any timer, or after `limitMs` of virtual
   * time. Like `advance`, it waits for earlier `advance` and `run` calls, and
   * its limit counts from the time at which it starts.
   */
  run<T>(promise: Promise<T>, limitMs = 6 * 60 * 60 * 1000): Promise<T> {
    // Observe the promise now so a rejection while the call waits in the
    // queue is never reported as unhandled.
    promise.catch(() => {});
    return this.#enqueue(() => this.#run(promise, limitMs));
  }

  async #run<T>(promise: Promise<T>, limitMs: number): Promise<T> {
    let settled = false;
    promise.then(
      () => (settled = true),
      () => (settled = true),
    );
    const deadline = this.#now + limitMs;
    for (;;) {
      await this.settle();
      if (settled) {
        return promise;
      }
      const next = this.#earliest();
      if (next === undefined) {
        throw new Error("virtual clock: deadlock, no timer is pending");
      }
      if (next.at > deadline) {
        throw new Error("virtual clock: time limit reached");
      }
      this.#fire(next);
    }
  }

  #earliest(): Timer | undefined {
    let best: Timer | undefined;
    for (const t of this.#timers) {
      if (
        best === undefined ||
        t.at < best.at ||
        (t.at === best.at && t.seq < best.seq)
      ) {
        best = t;
      }
    }
    return best;
  }

  #fire(timer: Timer): void {
    this.#timers.splice(this.#timers.indexOf(timer), 1);
    this.#now = Math.max(this.#now, timer.at);
    timer.resolve();
  }
}
