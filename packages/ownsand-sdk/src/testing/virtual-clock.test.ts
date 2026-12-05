// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { VirtualClock } from "./virtual-clock.ts";

describe("VirtualClock", () => {
  test("advance moves time to the target and fires timers in order", async () => {
    const clock = new VirtualClock();
    const fired: number[] = [];
    void clock.sleep(5).then(() => fired.push(clock.now()));
    void clock.sleep(3).then(() => fired.push(clock.now()));
    await clock.advance(10);
    expect(fired).toEqual([3, 5]);
    expect(clock.now()).toBe(10);
  });

  test("queued advances run in call order", async () => {
    const clock = new VirtualClock();
    await Promise.all([clock.advance(4), clock.advance(6)]);
    expect(clock.now()).toBe(10);
  });

  test("run jumps to the timer and reports deadlock and time limit", async () => {
    const clock = new VirtualClock();
    const seen = await clock.run(clock.sleep(10).then(() => clock.now()));
    expect(seen).toBe(10);
    await expect(clock.run(new Promise<void>(() => {}))).rejects.toThrow(
      "deadlock",
    );
    await expect(clock.run(clock.sleep(100), 50)).rejects.toThrow(
      "time limit reached",
    );
  });

  test("time never moves backwards when advance overlaps run", async () => {
    const clock = new VirtualClock();
    const advancing = clock.advance(1);
    const seen = await clock.run(clock.sleep(10).then(() => clock.now()));
    await advancing;
    expect(seen).toBe(10);
    expect(clock.now()).toBeGreaterThanOrEqual(seen);
  });

  test("a run queued before an advance gives the same result as awaiting in order", async () => {
    const clock = new VirtualClock();
    const running = clock.run(clock.sleep(100).then(() => clock.now()));
    const advancing = clock.advance(10).then(() => clock.now());
    expect(await running).toBe(100);
    expect(await advancing).toBe(110);
    expect(clock.now()).toBe(110);
    expect(clock.wallNow()).toBe(Date.UTC(2026, 10, 20, 12, 0, 0) + 110);
    const later = clock.sleep(5).then(() => clock.now());
    await clock.advance(5);
    expect(await later).toBe(115);
  });

  test("an advance queued before a run finishes first", async () => {
    const clock = new VirtualClock();
    const timer = clock.sleep(100).then(() => clock.now());
    const advancing = clock.advance(10).then(() => clock.now());
    const running = clock.run(timer);
    expect(await advancing).toBe(10);
    expect(await running).toBe(100);
    expect(clock.now()).toBe(100);
  });

  test("a short advance before a run does not rewind time (timers 1 and 100)", async () => {
    const clock = new VirtualClock();
    const fired: number[] = [];
    void clock.sleep(1).then(() => fired.push(clock.now()));
    const far = clock.sleep(100).then(() => clock.now());
    const advancing = clock.advance(10);
    const running = clock.run(far);
    await advancing;
    expect(await running).toBe(100);
    expect(fired).toEqual([1]);
    expect(clock.now()).toBe(100);
  });

  test("a failed run releases the queue for a queued advance", async () => {
    const clock = new VirtualClock();
    void clock.sleep(10);
    const limited = clock.sleep(100).then(() => clock.now());
    const running = clock.run(limited, 50);
    const advancing = clock.advance(100);
    await expect(running).rejects.toThrow("time limit reached");
    await advancing;
    // The run stopped at the 10 ms timer, so the advance ends at 10 + 100.
    expect(clock.now()).toBe(110);
    expect(await limited).toBe(100);
  });

  test("a deadlocked run releases the queue for a queued advance", async () => {
    const clock = new VirtualClock();
    const running = clock.run(new Promise<void>(() => {}));
    const advancing = clock.advance(7);
    await expect(running).rejects.toThrow("deadlock");
    await advancing;
    expect(clock.now()).toBe(7);
  });

  test("a promise that rejects while the run waits in the queue is still returned", async () => {
    const clock = new VirtualClock();
    const failing = clock.sleep(5).then(() => {
      throw new Error("boom");
    });
    const advancing = clock.advance(20);
    const running = clock.run(failing);
    await advancing;
    await expect(running).rejects.toThrow("boom");
  });

  test("sleep inserts timers while a run is active", async () => {
    const clock = new VirtualClock();
    const seen: number[] = [];
    const task = (async () => {
      await clock.sleep(10);
      seen.push(clock.now());
      await clock.sleep(5);
      seen.push(clock.now());
    })();
    await clock.run(task);
    expect(seen).toEqual([10, 15]);
  });
});
