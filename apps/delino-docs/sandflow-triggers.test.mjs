// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("SandFlow trigger guide explains skipped starts and available triggers", async () => {
  const page = await readFile(
    new URL("./docs/en/guide/sandflow/triggers.md", import.meta.url),
    "utf8",
  );
  const schedule = /^- \*\*Repeat every:\*\* (.+)$/mu.exec(page)?.[1];
  assert.ok(schedule, "the guide describes the repeat interval");
  assert.match(schedule, /running, waiting for input or approval, or paused/u);
  assert.match(
    schedule,
    /records a skip and checks again at the next interval/u,
  );
  assert.match(
    schedule,
    /Manual and event starts.*while an earlier run is unfinished/u,
  );
});
