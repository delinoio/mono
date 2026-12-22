// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { basename, delimiter, dirname, join, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const launcher = fileURLToPath(new URL("./dev.mjs", import.meta.url));
const packageDir = resolve(dirname(launcher), "..");
// The fake `go` is a POSIX shell script.
const skip = process.platform === "win32";

// The "build" records its -o path and TMPDIR, then writes a binary that records
// its own path. FAKE_BUILD_STATUS makes the build fail after it wrote output.
const fakeGo = `#!/bin/sh
while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done
printf '%s\\n%s\\n' "$out" "$TMPDIR" > "$RECORD_DIR/build" || exit 1
cat > "$out" <<'BINARY' || exit 1
#!/bin/sh
printf '%s\\n' "$0" > "$RECORD_DIR/server"
BINARY
chmod 755 "$out" || exit 1
exit "$FAKE_BUILD_STATUS"
`;

for (const [label, buildStatus] of [
  ["a successful build", 0],
  ["a failed build", 7],
]) {
  test(
    `a relative TMPDIR resolves against the invoking directory with ${label}`,
    { skip, timeout: 60_000 },
    (t) => {
      const scratch = realpathSync(
        mkdtempSync(join(tmpdir(), "accounts-api-dev-relative-")),
      );
      t.after(() => rmSync(scratch, { recursive: true, force: true }));
      // A unique name, so that the package directory check cannot see the
      // directory of another run.
      const relative = `rel-${basename(scratch)}`;
      const bin = join(scratch, "bin");
      const temporary = join(scratch, relative);
      mkdirSync(bin);
      mkdirSync(temporary);
      writeFileSync(join(bin, "go"), fakeGo);
      chmodSync(join(bin, "go"), 0o755);

      const run = spawnSync(process.execPath, [launcher], {
        cwd: scratch,
        encoding: "utf8",
        timeout: 45_000,
        env: {
          ...process.env,
          DATABASE_URL: "postgres://launcher@127.0.0.1:1/launcher",
          FAKE_BUILD_STATUS: String(buildStatus),
          PATH: `${bin}${delimiter}${process.env.PATH}`,
          RECORD_DIR: scratch,
          TMPDIR: relative,
        },
      });
      const output = `${run.stdout}${run.stderr}`;
      assert.equal(run.status, buildStatus, output);

      const [binary, buildTmpdir] = readFileSync(
        join(scratch, "build"),
        "utf8",
      ).split("\n");
      assert.equal(buildTmpdir, temporary, output);
      assert.equal(dirname(dirname(binary)), temporary, output);
      if (buildStatus === 0) {
        const server = readFileSync(join(scratch, "server"), "utf8").trim();
        assert.equal(server, binary, output);
      } else {
        assert.equal(existsSync(join(scratch, "server")), false, output);
      }
      assert.deepEqual(readdirSync(temporary), [], output);
      assert.equal(existsSync(join(packageDir, relative)), false, output);
    },
  );
}
