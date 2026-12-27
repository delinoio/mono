// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { expect, test } from "@rstest/core";
import { HOSTED_ACTIONS } from "./actions.ts";

test("the API permits every action that the console offers", () => {
  const source = readFileSync("../../oss-servers/gateway/managed.go", "utf8");
  const permits = source.slice(source.indexOf("func managedAction("));
  const permitted = new Set(
    [...permits.matchAll(/"([a-z_]+(?:\.[a-z_]+)?)"/g)].map(
      (match) => match[1],
    ),
  );
  expect(permitted.size).toBeGreaterThan(30);
  expect([...HOSTED_ACTIONS].filter((name) => !permitted.has(name))).toEqual(
    [],
  );
});
