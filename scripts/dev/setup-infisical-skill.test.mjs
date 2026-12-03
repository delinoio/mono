// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const skillPath = fileURLToPath(
  new URL("../../.agents/skills/setup-infisical-dev/SKILL.md", import.meta.url),
);
const posixOnly = {
  skip:
    process.platform === "win32" &&
    "the documented command is a POSIX sh command",
};
const SecretValue = "super-secret-value-do-not-print";

// Extracts the documented name-inventory command (the first sh block that runs
// `infisical export`) from the skill.
function inventoryCommand() {
  const blocks = [
    ...readFileSync(skillPath, "utf8").matchAll(/```sh\n([\s\S]*?)```/g),
  ];
  const block = blocks.find((match) => match[1].includes("infisical export"));
  assert.ok(block, "the skill documents an infisical export command");
  return block[1].replace("<folder>", "/servers/example");
}

// A fake CLI that follows the real CLI's logging: it reads LOG_LEVEL and
// LOG_DESTINATION from the environment and, unless a flag overrides them,
// prints debug lines to stdout before the JSON.
function writeFakeCli(dir) {
  const path = join(dir, "infisical");
  writeFileSync(
    path,
    `#!/bin/sh
level="$LOG_LEVEL"
destination="$LOG_DESTINATION"
for arg in "$@"; do
  case "$arg" in
    --log-level=*) level="\${arg#--log-level=}" ;;
    --log-destination=*) destination="\${arg#--log-destination=}" ;;
  esac
done
if [ "$level" = debug ]; then
  if [ "$destination" = stdout ]; then
    echo "DBG fetching secrets"
  else
    echo "DBG fetching secrets" >&2
  fi
fi
echo '[{"key":"B_NAME","value":"${SecretValue}"},{"key":"A_NAME","value":"${SecretValue}"}]'
`,
  );
  chmodSync(path, 0o755);
}

test(
  "inventory command yields names only despite inherited CLI logging variables",
  posixOnly,
  () => {
    const dir = mkdtempSync(join(tmpdir(), "skill-infisical-"));
    try {
      writeFakeCli(dir);
      const result = spawnSync("sh", ["-c", inventoryCommand()], {
        encoding: "utf8",
        env: {
          ...process.env,
          PATH: `${dir}${delimiter}${process.env.PATH}`,
          LOG_LEVEL: "debug",
          LOG_DESTINATION: "stdout",
          LOG_FORMAT: "json",
        },
      });
      assert.equal(result.status, 0, result.stderr);
      assert.equal(result.stdout, "A_NAME\nB_NAME\n");
      assert.ok(!result.stdout.includes(SecretValue));
      assert.ok(!result.stderr.includes(SecretValue));
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  },
);
