// SPDX-License-Identifier: Apache-2.0
//
// Tests that the build lock covers the real output tree: one lock for every
// spelling of a directory, and no overlap of nested output directories.
import assert from "node:assert/strict";
import {
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import { test } from "node:test";

import {
  outputFiles,
  overlapFixture,
  temporaryDirectory,
} from "./build.fixtures.mjs";
import { acquireBuildLock } from "./build.mjs";

// A junction is a directory link that Windows allows without privileges; the
// type is ignored on other platforms.
const link = (target, path) => symlinkSync(target, path, "junction");

const refusesLock = (lock) => (error) => {
  assert.match(error.message, /another build/);
  assert.ok(error.message.includes(`delete ${lock} and retry`), error.message);
  return true;
};

const assertBuiltBy = (id, out) => {
  for (const file of outputFiles(out)) {
    assert.ok(readFileSync(file, "utf8").startsWith(`${id} `), file);
  }
};

test("a directory and a link to it share one lock", (t) => {
  const root = temporaryDirectory(t, "sandcrew-bridge-alias-");
  const real = join(root, "real");
  const alias = join(root, "alias");
  mkdirSync(real);
  link(real, alias);

  for (const [first, second] of [
    [real, alias],
    [alias, real],
  ]) {
    const release = acquireBuildLock(first);
    assert.throws(() => acquireBuildLock(second), refusesLock(`${real}.lock`));
    release();
    assert.equal(existsSync(`${real}.lock`), false);
  }
  assert.equal(existsSync(`${alias}.lock`), false);
});

test(
  "a link to a missing directory locks its target",
  // Dangling directory links are not verified on Windows.
  { skip: process.platform === "win32" },
  (t) => {
    const root = temporaryDirectory(t, "sandcrew-bridge-dangling-");
    const target = join(root, "later", "out");
    const alias = join(root, "alias");
    link(target, alias);

    const release = acquireBuildLock(alias);
    assert.throws(
      () => acquireBuildLock(target),
      refusesLock(`${target}.lock`),
    );
    release();
  },
);

test("an output that is cleared and an output inside it exclude each other", (t) => {
  const root = temporaryDirectory(t, "sandcrew-bridge-nested-");
  const dist = join(root, "dist");
  const nested = join(dist, "deep", "nested");
  const clear = () => acquireBuildLock(dist, { clearsOutput: true });

  const releaseNested = acquireBuildLock(nested);
  assert.throws(clear, refusesLock(`${nested}.lock`));
  // The refused build keeps the lock of the other and releases its own.
  assert.ok(existsSync(`${nested}.lock`));
  assert.equal(existsSync(`${dist}.lock`), false);
  releaseNested();

  const releaseDist = clear();
  assert.throws(
    () => acquireBuildLock(join(dist, "new", "out")),
    refusesLock(`${dist}.lock`),
  );
  // The refused build created nothing inside the output of the other.
  assert.equal(existsSync(join(dist, "new")), false);
  releaseDist();
});

test("disjoint outputs and unrelated lock entries do not block a build", (t) => {
  const root = temporaryDirectory(t, "sandcrew-bridge-disjoint-");
  const dist = join(root, "dist");
  const releaseA = acquireBuildLock(join(dist, "a"));
  const releaseB = acquireBuildLock(join(dist, "b"));
  releaseA();
  releaseB();

  // A lock file and a lock directory with other content are not build locks.
  writeFileSync(join(root, "dist.lock"), "");
  writeFileSync(join(dist, "tool.lock"), "");
  mkdirSync(join(dist, "data.lock"));
  writeFileSync(join(dist, "data.lock", "content"), "");
  acquireBuildLock(join(dist, "a"))();
});

test("clearing a link does not look for locks behind it", (t) => {
  const root = temporaryDirectory(t, "sandcrew-bridge-linked-dist-");
  const elsewhere = join(root, "elsewhere");
  const dist = join(root, "dist");
  mkdirSync(elsewhere);
  link(elsewhere, dist);

  // Clearing dist removes the link only, so a build behind it is disjoint.
  const releaseInner = acquireBuildLock(join(elsewhere, "inner"));
  const releaseDist = acquireBuildLock(dist, { clearsOutput: true });
  assert.ok(existsSync(`${dist}.lock`));
  releaseDist();
  releaseInner();
});

// Starts the holder, waits for its first compilation and simulates output that
// it already wrote.
async function hold(fixture, id, args, out) {
  const holder = fixture.run(id, args);
  await fixture.waitFor(`started-${id}`);
  const written = join(out, "linux-amd64", "written");
  writeFileSync(written, id);
  return { holder, written };
}

async function assertRefused(fixture, id, args, lock) {
  const refused = await fixture.run(id, args).exited;
  assert.equal(refused.status, 1);
  assert.ok(refused.stderr.includes("another build"), refused.stderr);
  assert.ok(
    refused.stderr.includes(`delete ${lock} and retry`),
    refused.stderr,
  );
  // The refused build never started Go.
  assert.equal(existsSync(join(fixture.state, `started-${id}`)), false);
}

const overlaps = [
  {
    name: "custom through a link, then custom",
    first: ["--out", "alias"],
    second: ["--out", "real"],
    out: "real",
    lock: "real.lock",
  },
  {
    name: "custom, then custom through a link",
    first: ["--out", "real"],
    second: ["--out", "alias"],
    out: "real",
    lock: "real.lock",
  },
  {
    name: "custom through a link to dist, then default",
    first: ["--out", "dist-alias"],
    second: [],
    out: "dist",
    lock: "dist.lock",
  },
  {
    name: "default, then custom through a link to dist",
    first: [],
    second: ["--out", "dist-alias"],
    out: "dist",
    lock: "dist.lock",
  },
  {
    name: "custom inside dist, then default",
    first: ["--out", "dist/nested"],
    second: [],
    out: "dist/nested",
    lock: "dist/nested.lock",
  },
  {
    name: "default, then custom inside dist",
    first: [],
    second: ["--out", "dist/nested"],
    out: "dist",
    lock: "dist.lock",
  },
];

for (const { name, first, second, out, lock } of overlaps) {
  test(
    `overlapping builds are refused: ${name}`,
    { skip: process.platform === "win32" },
    async (t) => {
      const fixture = overlapFixture(t);
      const at = (path) => join(fixture.fixture, path);
      const absolute = (args) =>
        args.map((arg, i) => (args[i - 1] === "--out" ? at(arg) : arg));
      mkdirSync(at("real"));
      mkdirSync(at("dist"));
      link(at("real"), at("alias"));
      link(at("dist"), at("dist-alias"));

      const { holder, written } = await hold(
        fixture,
        "first",
        absolute(first),
        at(out),
      );
      await assertRefused(fixture, "second", absolute(second), at(lock));
      assert.ok(existsSync(at(lock)));
      assert.equal(readFileSync(written, "utf8"), "first");

      fixture.release("first");
      const result = await holder.exited;
      assert.equal(result.status, 0, result.stderr);
      assertBuiltBy("first", at(out));
      assert.equal(existsSync(at(lock)), false);
    },
  );
}

test(
  "sibling outputs inside dist overlap and a later default build replaces dist",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = overlapFixture(t);
    const dist = join(fixture.fixture, "dist");
    const a = join(dist, "a");
    const b = join(dist, "b");

    const first = fixture.run("a", ["--out", a]);
    const second = fixture.run("b", ["--out", b]);
    await fixture.waitFor("started-a");
    await fixture.waitFor("started-b");
    fixture.release("a");
    fixture.release("b");
    assert.equal((await first.exited).status, 0);
    assert.equal((await second.exited).status, 0);
    assertBuiltBy("a", a);
    assertBuiltBy("b", b);

    fixture.release("default");
    assert.equal((await fixture.run("default", []).exited).status, 0);
    assertBuiltBy("default", dist);
    assert.equal(readdirSync(dist).includes("a"), false);
  },
);
