// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
  mkdirSync,
  mkdtempDisposableSync,
  readFileSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { resolve } from "node:path";
import { test } from "node:test";
import { invoke as delidev } from "../../apps/console/e2e/mobile/delidev.mjs";
import { invoke as lino } from "../../apps/console/e2e/mobile/lino.mjs";
import { qaIosProject, selectDevice } from "./qa/mobile.mjs";
import { createReport } from "./qa/report.mjs";
import { parseBashArgs } from "./qa/run.mjs";

test("Console stays the default and mobile requires one app and platform", () => {
  assert.deepEqual(parseBashArgs([]), parseBashArgs(["--app", "console"]));
  assert.deepEqual(parseBashArgs(["--product", "sandflow"]).areas, [
    "sandflow",
  ]);
  for (const app of ["lino", "delidev"])
    for (const platform of ["ios", "android"]) {
      const args = ["--app", app, "--platform", platform];
      assert.deepEqual(parseBashArgs([...args, "--device", "id", "--smoke"]), {
        app,
        platform,
        device: "id",
        smoke: true,
        areas: [`${app}-${platform}`],
        model: "gpt-6-luna",
        reasoningEffort: "high",
        concurrency: 1,
      });
      assert.throws(() => parseBashArgs([...args, "--product", "console"]));
      assert.throws(() => parseBashArgs([...args, "--concurrency", "2"]));
    }
  for (const args of [
    ["--app", "lino"],
    ["--app", "unknown"],
    ["--app", "delidev", "--platform", "web"],
    ["--device", "id"],
    ["--platform", "android"],
    ["--smoke"],
    ["--product", "lino"],
  ])
    assert.throws(() => parseBashArgs(args));
});

test("Mobile exploration accepts model and effort overrides", () => {
  const args = ["--app", "lino", "--platform", "ios"];
  assert.deepEqual(
    parseBashArgs([...args, "--model=another-model", "--reasoning-effort=low"]),
    { ...parseBashArgs(args), model: "another-model", reasoningEffort: "low" },
  );
});

test("Mobile reports keep a single area without a Console scenario directory", () => {
  using temp = mkdtempDisposableSync(resolve(tmpdir(), "qa-mobile-"));
  const job = { area: "lino-ios" };
  const report = createReport(temp.path, [job], "Mobile");
  const finding = {
    id: "clip",
    kind: "warning",
    severity: 1,
    path: "Chat",
    title: "Clipped draft",
    actual: "Text cut off",
    expected: "Visible draft",
    reproduction: ["Type a draft"],
    artifactId: "proof",
  };
  report.record(job, finding);
  const run = {
    exitCode: 0,
    explore: {
      steps: [{ status: "passed" }],
      ended: "finished",
      findings: [finding],
    },
    results: [
      {
        attempts: [
          {
            artifacts: [{ kind: "screenshot", id: "proof", path: "draft.png" }],
          },
        ],
      },
    ],
  };
  mkdirSync(resolve(temp.path, job.area));
  writeFileSync(
    resolve(temp.path, job.area, "report.json"),
    JSON.stringify({ run }),
  );
  assert.equal(report.finish(), 0);
  const markdown = readFileSync(resolve(temp.path, "summary.md"), "utf8");
  assert.match(markdown, /# Local Mobile Bug Bash/);
  assert.ok(markdown.includes("./lino-ios/report.json"));
  assert.ok(markdown.includes("./lino-ios/results/draft.png"));
  assert.deepEqual(
    JSON.parse(readFileSync(resolve(temp.path, "findings.jsonl"), "utf8")),
    { ...job, finding },
  );
});

test("Lino stages QA app and share identifiers for debug and release", () => {
  const project = resolve(
    import.meta.dirname,
    "../../apps/lino/src-tauri/gen/apple/lino.xcodeproj/project.pbxproj",
  );
  const staged = qaIosProject(project, "io.delino.lino", "io.delino.lino.qa");
  const identifiers = Array.from(
    staged.matchAll(/PRODUCT_BUNDLE_IDENTIFIER = (.+?);/g),
    (match) => match[1],
  );
  assert.deepEqual(identifiers.sort(), [
    "io.delino.lino.qa",
    "io.delino.lino.qa",
    "io.delino.lino.qa.share",
    "io.delino.lino.qa.share",
  ]);
});

test("iOS requires an available, booted iOS simulator", () => {
  const booted = { udid: "phone", state: "Booted", isAvailable: true };
  const listing = JSON.stringify({
    devices: {
      "runtime.iOS-26": [
        booted,
        { ...booted, udid: "off", state: "Shutdown" },
        { ...booted, udid: "old", isAvailable: false },
      ],
      "runtime.watchOS-26": [{ ...booted, udid: "watch" }],
    },
  });
  assert.equal(selectDevice("ios", undefined, listing), "phone");
  for (const device of ["off", "old", "watch", "missing"])
    assert.throws(() => selectDevice("ios", device, listing));
});

test("Android never defaults to physical, offline or ambiguous devices", () => {
  const listing =
    "List of devices attached\nphysical\tdevice\nemulator-5554\toffline\n";
  for (const device of [undefined, "physical", "emulator-5554"])
    assert.throws(() => selectDevice("android", device, listing));
  const single = listing + "emulator-5556\tdevice\n";
  assert.equal(selectDevice("android", undefined, single), "emulator-5556");
  const multiple = single + "emulator-5558\tdevice\n";
  assert.throws(() => selectDevice("android", undefined, multiple));
  assert.equal(
    selectDevice("android", "emulator-5558", multiple),
    "emulator-5558",
  );
});

test("DeliDev transcript polling does not append the same event twice", async () => {
  const events = async (afterSequence) => {
    const reply = await delidev("sand_rpc", {
      path: "/delino.sandcrew.v1.SessionService/ListSessionEvents",
      body: { afterSequence },
    });
    return JSON.parse(reply.body).events;
  };
  const initial = await events();
  assert.equal(initial.length, 1);
  assert.deepEqual(await events(initial[0].sequence), []);
  assert.deepEqual(await events("0"), initial);
});

test("Lino iOS starts with an empty share inbox", async () => {
  assert.equal(await lino("lino_share", { sessionId: "alice" }), null);
  await assert.rejects(lino("lino_finish_share"), /Unsupported QA/);
});

test("QA replies expose synthetic data and reject unsupported commands", async () => {
  const sessions = await delidev("sand_rpc", {
    path: "/delino.sandcrew.v1.SessionService/ListSessions",
  });
  assert.equal(JSON.parse(sessions.body).sessions[0].label, "Review tests");
  const search = (query) =>
    lino("lino_rpc", {
      procedure: "/delino.lino.v1.LinoService/ListMemories",
      message: { query },
    });
  assert.equal((await search("launch")).memories[0].title, "Launch plan");
  assert.deepEqual((await search("missing")).memories, []);
  await assert.rejects(
    delidev("sand_rpc", { path: "/StartSession" }),
    /Unsupported QA/,
  );
  await assert.rejects(lino("lino_open"), /Unsupported QA/);
});
