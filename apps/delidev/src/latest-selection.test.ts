// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { createLatestSelection } from "./latest-selection.ts";

const settled = () => new Promise((resolve) => setImmediate(resolve));

test("the latest selection reports its failure and a retry does not", async () => {
  const select = createLatestSelection();
  const failures: unknown[] = [];
  const error = new Error("catalog");
  select(Promise.reject(error), (failure) => failures.push(failure));
  await settled();
  expect(failures).toEqual([error]);

  select(Promise.resolve(), (failure) => failures.push(failure));
  await settled();
  expect(failures).toEqual([error]);
});

test("a superseded selection that fails late reports nothing", async () => {
  const select = createLatestSelection();
  const failures: unknown[] = [];
  const earlier = Promise.withResolvers<void>();
  select(earlier.promise, (failure) => failures.push(failure));
  select(Promise.resolve(), (failure) => failures.push(failure));
  await settled();
  earlier.reject(new Error("catalog"));
  await settled();
  expect(failures).toEqual([]);
});
