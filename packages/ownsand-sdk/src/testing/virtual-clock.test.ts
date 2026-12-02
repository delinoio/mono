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
});
