// SPDX-License-Identifier: Apache-2.0

import { expect, test } from "@rstest/core";
import { AsyncQueue } from "./queue.ts";

test.each([
  { failed: true, state: "a failed" },
  { failed: false, state: "an ended" },
])(
  "discard clears $state queue before the consumer resumes",
  async ({ failed }) => {
    const queue = new AsyncQueue<string>();
    const iterator = queue[Symbol.asyncIterator]();
    queue.push("first", 5);
    expect(await iterator.next()).toEqual({ done: false, value: "first" });
    queue.push("second", 6);
    queue.push("third", 5);
    queue.push("fourth", 6);
    if (failed) {
      queue.fail(new Error("peer stream failed"));
    } else {
      queue.end();
    }
    expect(queue.length).toBe(3);
    expect(queue.bytes).toBe(17);

    const reason = new Error("caller cancelled");
    queue.discard(reason);

    expect(queue.length).toBe(0);
    expect(queue.bytes).toBe(0);
    await expect(iterator.next()).rejects.toBe(reason);
  },
);

test("fail keeps queued items in order before reporting the failure", async () => {
  const queue = new AsyncQueue<string>();
  const iterator = queue[Symbol.asyncIterator]();
  const failure = new Error("peer stream failed");
  queue.push("first", 5);
  queue.push("second", 6);
  queue.fail(failure);

  expect(await iterator.next()).toEqual({ done: false, value: "first" });
  expect(await iterator.next()).toEqual({ done: false, value: "second" });
  await expect(iterator.next()).rejects.toBe(failure);
});
