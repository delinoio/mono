// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { test } from "node:test";
import { createLatestSelection } from "./latest-selection.ts";

const settled = () => new Promise((resolve) => setImmediate(resolve));

test("the latest selection reports its failure and a retry does not", async () => {
  const select = createLatestSelection();
  const failures = [];
  const error = new Error("catalog");
  select(Promise.reject(error), (failure) => failures.push(failure));
  await settled();
  assert.deepEqual(failures, [error]);

  select(Promise.resolve(), (failure) => failures.push(failure));
  await settled();
  assert.deepEqual(failures, [error]);
});

test("a superseded selection that fails late reports nothing", async () => {
  const select = createLatestSelection();
  const failures = [];
  const earlier = Promise.withResolvers();
  select(earlier.promise, (failure) => failures.push(failure));
  select(Promise.resolve(), (failure) => failures.push(failure));
  await settled();
  earlier.reject(new Error("catalog"));
  await settled();
  assert.deepEqual(failures, []);
});
