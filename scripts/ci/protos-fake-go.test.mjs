// SPDX-License-Identifier: Apache-2.0
//
// Tests that the fake `go` of the protobuf generation tests accepts only the
// pinned buf invocation. Without this check, the generation tests cannot detect
// a change of the Go subcommand, buf module or buf version in scripts/protos.sh.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fakeGo } from "./protos-fake-go.mjs";

// The fake is a bash script, as is the script that it serves.
const skip = process.platform === "win32" && "the fake go needs bash";

const buf = "github.com/bufbuild/buf/cmd/buf";

// Runs `go <goArgs> generate --output <dir>` with the fake.
function generate(t, goArgs) {
  const dir = mkdtempSync(join(tmpdir(), "protos-fake-go-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const go = join(dir, "go");
  writeFileSync(go, fakeGo);
  chmodSync(go, 0o755);
  const out = join(dir, "out");
  const env = { ...process.env };
  delete env.FAKE_GO_FAIL;
  delete env.FAKE_GO_EMPTY_TARGET;
  delete env.FAKE_GO_PAUSE_FORMAT;
  const result = spawnSync(go, [...goArgs, "generate", "--output", out], {
    cwd: dir,
    env,
    encoding: "utf8",
  });
  return { result, out };
}

test("the fake go generates bindings for the pinned buf", { skip }, (t) => {
  const { result, out } = generate(t, ["run", `${buf}@v1.72.0`]);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    readFileSync(join(out, "delino", "ownsand", "v1", "new.pb.go"), "utf8"),
    "new go\n",
  );
});

for (const [change, goArgs] of [
  ["Go subcommand", ["not-run", `${buf}@v1.72.0`]],
  ["buf module", ["run", "example.invalid/mock/cmd/other@v1.72.0"]],
  ["buf version", ["run", `${buf}@v0.0.0`]],
]) {
  test(`the fake go rejects another ${change}`, { skip }, (t) => {
    const { result, out } = generate(t, goArgs);
    assert.equal(result.status, 2, result.stderr);
    assert.match(result.stderr, /fake go: unexpected go invocation/);
    assert.equal(existsSync(out), false);
  });
}
