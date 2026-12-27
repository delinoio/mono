// SPDX-License-Identifier: Apache-2.0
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
import { delimiter, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const skillPath = fileURLToPath(
  new URL("../../.agents/skills/setup-infisical-dev/SKILL.md", import.meta.url),
);
const productionPath = fileURLToPath(
  new URL(
    "../../.agents/skills/setup-infisical-dev/references/production.md",
    import.meta.url,
  ),
);
const VerifiedOrigin = "https://infisical.example.org";
const posixOnly = {
  skip:
    process.platform === "win32" &&
    "the documented command is a POSIX sh command",
};
const SecretValue = "super-secret-value-do-not-print";

const LinkedProjectId = "11111111-1111-4111-8111-111111111111";
const LinkedOrganizationId = "22222222-2222-4222-8222-222222222222";
const ForeignProjectId = "99999999-9999-4999-8999-999999999999";
const ForeignToken = "foreign-token-do-not-use";
const OrgListDiagnostic = "error: organization lookup failed";
const SelectorNames = [
  "INFISICAL_TOKEN",
  "INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN",
  "TOKEN",
  "INFISICAL_PROJECT_ID",
];

function skillText(path = skillPath) {
  // A Windows checkout can convert the file to CRLF line endings.
  return readFileSync(path, "utf8").replace(/\r\n/g, "\n");
}

function shBlocks(path = skillPath) {
  return [...skillText(path).matchAll(/```sh\n([\s\S]*?)```/g)].map(
    (match) => match[1],
  );
}

// Extracts the documented name-inventory command (the first sh block that runs
// `infisical export`) from the skill.
function inventoryCommand() {
  const block = shBlocks().find((text) => text.includes("infisical export"));
  assert.ok(block, "the skill documents an infisical export command");
  return block.replace("<folder>", "/servers/example");
}

// Extracts the documented target-resolution block (the sh block that looks up
// the linked project).
function targetCommand(environment = "dev") {
  const block = shBlocks().find((text) =>
    text.includes("infisical secrets-manager projects get"),
  );
  assert.ok(block, "the skill documents a target resolution command");
  return block
    .replace("<environment>", environment)
    .replace("<verified-origin>", VerifiedOrigin);
}

function productionInventory(server = "accounts-api") {
  const block = shBlocks(productionPath).find((text) =>
    text.includes("infisical export"),
  );
  assert.ok(block, "production documents a scoped inventory command");
  return block
    .replace("<server>", server)
    .replace("<verified-origin>", VerifiedOrigin);
}

// The table that `infisical org list` prints. The CLI writes it through Go's
// text/tabwriter with a padding of 2 spaces, so it holds no TAB characters and
// every column except the last is as wide as its longest cell in code points,
// plus 2.
function orgTable(...organizations) {
  const rows = [["CURRENT", "NAME", "SLUG", "ID"], ...organizations];
  const length = (cell) => Array.from(cell).length;
  const widths = [0, 1, 2].map(
    (column) => Math.max(...rows.map((row) => length(row[column]))) + 2,
  );
  return rows
    .map((row) => {
      const cells = widths.map(
        (width, column) =>
          row[column] + " ".repeat(width - length(row[column])),
      );
      return `${cells.join("")}${row[3]}\n`;
    })
    .join("");
}

const OtherOrganization = ["", "Other Org", "other-org", ForeignProjectId];

// The organization lists that the fake CLI can print, by ORG_LIST_ROWS value.
const OrgLists = {
  all: orgTable(
    ["*", "Dev Org", "dev-org", LinkedOrganizationId],
    OtherOrganization,
  ),
  // The CLI lists a sub-organization under its parent with a name prefix. The
  // emoji make the code point length of the name differ from its UTF-16 length.
  "sub-organization": orgTable(OtherOrganization, [
    "*",
    "  └─ 🚀🚀🚀 Dev Org",
    "dev-org",
    LinkedOrganizationId,
  ]),
  unmatched: orgTable(["*", "Other Org", "other-org", ForeignProjectId]),
  none: "",
};

// A fake CLI that follows the real CLI's logging: it reads LOG_LEVEL and
// LOG_DESTINATION from the environment and, unless a flag overrides them,
// prints debug lines to stdout before the JSON. It also follows the real CLI's
// project selection: INFISICAL_PROJECT_ID and token variables win over the
// project in `.infisical.yaml` of the working directory. Every call appends the
// selectors that it saw, the project that it resolved and its arguments to the
// file named by CALL_LOG.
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
linked=$(sed -n 's/^[[:space:]]*project-id:[[:space:]]*//p' .infisical.yaml | head -n 1)
project="\${INFISICAL_PROJECT_ID:-$linked}"
echo "project=$project token=\${INFISICAL_TOKEN-unset} ua=\${INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN-unset} legacy=\${TOKEN-unset} args=$*" >> "$CALL_LOG"
if [ "$level" = debug ]; then
  if [ "$destination" = stdout ]; then
    echo "DBG fetching secrets"
  else
    echo "DBG fetching secrets" >&2
  fi
fi
case "$1 $2 $3" in
  "secrets-manager projects get")
    echo '{"id":"'"$4"'","name":"Dev Project","slug":"dev-project","type":"secret-manager","orgId":"${LinkedOrganizationId}"}'
    ;;
  "org list "*)
    cat "org-list-\${ORG_LIST_ROWS-all}.txt"
    if [ -n "$ORG_LIST_STATUS" ]; then
      echo "${OrgListDiagnostic}: ${LinkedOrganizationId}" >&2
      exit "$ORG_LIST_STATUS"
    fi
    ;;
  *)
    echo '[{"key":"B_NAME","value":"${SecretValue}"},{"key":"A_NAME","value":"${SecretValue}"}]'
    if [ -n "$EXPORT_STATUS" ]; then
      echo "${SecretValue}" >&2
      exit "$EXPORT_STATUS"
    fi
    ;;
esac
`,
  );
  chmodSync(path, 0o755);
}

// A temporary checkout root that holds the fake CLI, a `.infisical.yaml` that
// links the project, and the call log.
function withCheckout(run) {
  const dir = mkdtempSync(join(tmpdir(), "skill-infisical-"));
  try {
    writeFakeCli(dir);
    for (const [rows, table] of Object.entries(OrgLists)) {
      writeFileSync(join(dir, `org-list-${rows}.txt`), table);
    }
    writeFileSync(
      join(dir, ".infisical.yaml"),
      `version: 1\nsecrets-management:\n  project-id: ${LinkedProjectId}\n`,
    );
    const callLog = join(dir, "calls.log");
    const env = {
      ...process.env,
      PATH: `${dir}${delimiter}${process.env.PATH}`,
      CALL_LOG: callLog,
      // Inherited selectors that point at another project.
      INFISICAL_TOKEN: ForeignToken,
      INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN: ForeignToken,
      TOKEN: ForeignToken,
      INFISICAL_PROJECT_ID: ForeignProjectId,
    };
    return run({ dir, env, callLog });
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

function calls(callLog) {
  return existsSync(callLog)
    ? readFileSync(callLog, "utf8").trim().split("\n")
    : [];
}

test(
  "inventory command yields names only despite inherited CLI logging variables",
  posixOnly,
  () => {
    withCheckout(({ dir, env }) => {
      const result = spawnSync("sh", ["-c", inventoryCommand()], {
        encoding: "utf8",
        cwd: dir,
        env: {
          ...env,
          LOG_LEVEL: "debug",
          LOG_DESTINATION: "stdout",
          LOG_FORMAT: "json",
        },
      });
      assert.equal(result.status, 0, result.stderr);
      assert.equal(result.stdout, "A_NAME\nB_NAME\n");
      assert.ok(!result.stdout.includes(SecretValue));
      assert.ok(!result.stderr.includes(SecretValue));
    });
  },
);

test(
  "inventory command uses the linked project despite inherited selectors",
  posixOnly,
  () => {
    withCheckout(({ dir, env, callLog }) => {
      const result = spawnSync("sh", ["-c", inventoryCommand()], {
        encoding: "utf8",
        cwd: dir,
        env,
      });
      assert.equal(result.status, 0, result.stderr);
      const [call, ...rest] = calls(callLog);
      assert.equal(rest.length, 0);
      assert.ok(call.includes(`project=${LinkedProjectId}`), call);
      assert.ok(call.includes("token=unset ua=unset legacy=unset"), call);
      assert.ok(call.includes("--env=dev"), call);
      assert.ok(!call.includes(ForeignToken), call);
      assert.ok(!call.includes(ForeignProjectId), call);
    });
  },
);

test(
  "production targets the confirmed host and exports only direct shared names",
  posixOnly,
  () => {
    withCheckout(({ dir, env, callLog }) => {
      const options = {
        encoding: "utf8",
        cwd: dir,
        env: {
          ...env,
          INFISICAL_ENVIRONMENT: "dev",
          INFISICAL_SECRET_PATH: "/apps/example",
          INFISICAL_DOMAIN: "https://other.example.org",
          LOG_LEVEL: "debug",
          LOG_DESTINATION: "stdout",
        },
      };
      const target = spawnSync("sh", ["-c", targetCommand("prod")], options);
      assert.equal(target.status, 0, target.stderr);
      assert.equal(
        target.stdout,
        "project: Dev Project\norganization: Dev Org\nenvironment: prod\n",
      );
      const result = spawnSync("bash", ["-c", productionInventory()], options);
      assert.equal(result.status, 0, result.stderr);
      assert.equal(result.stdout, "A_NAME\nB_NAME\n");
      assert.equal(result.stderr, "");
      const recorded = calls(callLog);
      assert.equal(recorded.length, 3);
      for (const call of recorded) {
        assert.ok(call.includes(`--domain=${VerifiedOrigin}`), call);
        assert.ok(call.includes(`project=${LinkedProjectId}`), call);
        assert.ok(call.includes("token=unset ua=unset legacy=unset"), call);
      }
      const flags = recorded[2].split(" ");
      for (const flag of [
        "--env=prod",
        "--path=/servers/accounts-api",
        "--include-imports=false",
        "--secret-overriding=false",
        "--expand=false",
      ]) {
        assert.ok(flags.includes(flag), flag);
      }
    });
  },
);

test("prod rejects failed exports even with valid JSON", posixOnly, () => {
  withCheckout(({ dir, env }) => {
    const result = spawnSync("bash", ["-c", productionInventory()], {
      encoding: "utf8",
      cwd: dir,
      env: { ...env, EXPORT_STATUS: "7" },
    });
    assert.notEqual(result.status, 0);
    assert.equal(result.stdout, "");
    assert.equal(result.stderr, "");
  });
});

test("production requires a verified organization", posixOnly, () => {
  withCheckout(({ dir, env }) => {
    const result = spawnSync("sh", ["-c", targetCommand("prod")], {
      encoding: "utf8",
      cwd: dir,
      env: { ...env, ORG_LIST_ROWS: "unmatched" },
    });
    assert.notEqual(result.status, 0);
    assert.equal(result.stdout, "");
    assert.ok(!result.stderr.includes(LinkedOrganizationId));
  });
});

test("unsupported targets stop before contacting Infisical", posixOnly, () => {
  withCheckout(({ dir, env, callLog }) => {
    for (const command of [
      targetCommand("staging"),
      productionInventory("../apps/example"),
      productionInventory("accounts-api/child"),
    ]) {
      const result = spawnSync("bash", ["-c", command], { cwd: dir, env });
      assert.notEqual(result.status, 0);
    }
    assert.deepEqual(calls(callLog), []);
  });
});

test(
  "target block shows display names only and uses the linked project",
  posixOnly,
  () => {
    withCheckout(({ dir, env, callLog }) => {
      const result = spawnSync("sh", ["-c", targetCommand()], {
        encoding: "utf8",
        cwd: dir,
        env,
      });
      assert.equal(result.status, 0, result.stderr);
      assert.equal(
        result.stdout,
        "project: Dev Project\norganization: Dev Org\nenvironment: dev\n",
      );
      for (const id of [
        LinkedProjectId,
        LinkedOrganizationId,
        ForeignProjectId,
      ]) {
        assert.ok(!result.stdout.includes(id), "stdout must not show an ID");
        assert.ok(!result.stderr.includes(id), "stderr must not show an ID");
      }
      const recorded = calls(callLog);
      assert.equal(recorded.length, 2);
      for (const call of recorded) {
        assert.ok(call.includes(`project=${LinkedProjectId}`), call);
        assert.ok(call.includes("token=unset ua=unset legacy=unset"), call);
      }
      assert.ok(
        recorded[0].includes(`projects get ${LinkedProjectId}`),
        recorded[0],
      );
    });
  },
);

for (const [name, rows] of [
  ["no rows", "none"],
  ["a matching row", "all"],
]) {
  test(
    `target block fails without a target when org list fails after ${name}`,
    posixOnly,
    () => {
      withCheckout(({ dir, env }) => {
        const result = spawnSync("sh", ["-c", targetCommand()], {
          encoding: "utf8",
          cwd: dir,
          env: { ...env, ORG_LIST_ROWS: rows, ORG_LIST_STATUS: "7" },
        });
        assert.notEqual(result.status, 0, result.stdout);
        assert.equal(result.stdout, "");
        assert.ok(result.stderr.includes(OrgListDiagnostic), result.stderr);
        assert.ok(!result.stderr.includes(LinkedOrganizationId));
      });
    },
  );
}

test(
  "target block prints the own name of a linked sub-organization",
  posixOnly,
  () => {
    withCheckout(({ dir, env }) => {
      const result = spawnSync("sh", ["-c", targetCommand()], {
        encoding: "utf8",
        cwd: dir,
        env: { ...env, ORG_LIST_ROWS: "sub-organization" },
      });
      assert.equal(result.status, 0, result.stderr);
      assert.equal(
        result.stdout,
        "project: Dev Project\norganization: 🚀🚀🚀 Dev Org\nenvironment: dev\n",
      );
    });
  },
);

test(
  "target block reports an unknown organization when no row matches",
  posixOnly,
  () => {
    withCheckout(({ dir, env }) => {
      const result = spawnSync("sh", ["-c", targetCommand()], {
        encoding: "utf8",
        cwd: dir,
        env: { ...env, ORG_LIST_ROWS: "unmatched" },
      });
      assert.equal(result.status, 0, result.stderr);
      assert.equal(
        result.stdout,
        "project: Dev Project\norganization: unknown\nenvironment: dev\n",
      );
    });
  },
);

test("the letter-case check prints only the names of selector variants", () => {
  const block = shBlocks().find((text) => text.includes("name.toUpperCase()"));
  assert.ok(block, "the skill documents a letter-case check");
  const script = block.slice(block.indexOf("'") + 1, block.lastIndexOf("'"));
  const run = (variables) => {
    const env = Object.fromEntries(
      Object.entries(process.env).filter(
        ([name]) => !SelectorNames.includes(name.toUpperCase()),
      ),
    );
    return spawnSync(process.execPath, ["-e", script], {
      encoding: "utf8",
      env: { ...env, ...variables },
    });
  };

  const variant = run({ Infisical_Token: SecretValue });
  assert.equal(variant.status, 0, variant.stderr);
  assert.equal(variant.stdout, "Infisical_Token\n");
  assert.equal(variant.stderr, "");

  // The exact spellings need no action, because `env -u` removes them.
  const exact = run({ INFISICAL_TOKEN: SecretValue, TOKEN: SecretValue });
  assert.equal(exact.status, 0, exact.stderr);
  assert.equal(exact.stdout, "");
});

test("every documented CLI command clears the project and token selectors", () => {
  const prefix = SelectorNames.map((name) => `-u ${name}`).join(" ");
  const commands = [];
  for (const block of [...shBlocks(), ...shBlocks(productionPath)]) {
    // Join the shell line continuations, then keep each command that starts a
    // process that reads the Infisical project: the CLI itself.
    for (const line of block.replace(/\\\n\s*/g, " ").split("\n")) {
      if (
        /(^|[\s(])infisical (export|org list|secrets-manager) /.test(line) &&
        !line.includes("console.")
      ) {
        commands.push(line);
      }
    }
  }
  assert.ok(commands.length >= 3, "the skill documents CLI commands");
  for (const command of commands) {
    assert.ok(
      command.includes(`env ${prefix} `),
      `missing selector prefix: ${command}`,
    );
    assert.ok(!/--projectId|--token/.test(command), command);
  }
  // The startup check runs the launcher behind the same prefix.
  assert.ok(
    skillText().includes(`env ${prefix} pnpm --filter <package> dev`),
    "the startup check clears the selectors",
  );
});
