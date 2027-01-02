// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, test } from "@rstest/core";

const script = fileURLToPath(new URL("../scripts/lint.mjs", import.meta.url));
const header = "// SPDX-License-Identifier: Apache-2.0\n";
const nodeSource =
  header +
  'import { readFileSync } from "node:fs";\nexport { readFileSync };\n';
const success = { status: 0, stdout: "sandrun-sdk: lint passed\n", stderr: "" };
const nodeDiagnostic =
  "runtime sources must not import Node.js built-in modules";
const testSuffixDiagnostic =
  "Rstest does not run this test suffix; rename the file to use the .test.ts suffix";

function lint(source: string, name = "imports.ts") {
  const root = mkdtempSync(join(tmpdir(), "sandrun-sdk-lint-"));
  try {
    const path = join(root, name);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, source);
    const { status, stdout, stderr, error } = spawnSync(
      process.execPath,
      [script, root],
      {
        encoding: "utf8",
      },
    );
    if (error) throw error;
    return { status, stdout, stderr };
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
}

describe("sandrun-sdk lint module specifiers", () => {
  test.each([
    'import fs from "node:fs";',
    'import "node:fs";',
    'import "node:unknown";',
    'export { readFile } from "node:fs";',
    'type Stats = import("node:fs").Stats;',
    'import fs = require("node:fs");',
    "export import fs = require('node:fs');",
    "void import('node:fs');",
    "void import(`node:fs`);",
    'void import("node:fs", { with: { type: "json" } });',
    'require("node:fs");',
    'const fs = require("node:fs");',
    "require(`node:fs`);",
    'require?.("node:fs");',
    '(require as NodeRequire)("node:fs");',
    'const read = require("node:fs").readFileSync;',
  ])("rejects runtime Node.js dependencies in %s", (statement) => {
    expect(lint(header + statement)).toEqual({
      status: 1,
      stdout: "",
      stderr: `imports.ts: ${nodeDiagnostic}\n`,
    });
  });

  test.each(["fs", "fs/promises", "child_process"])(
    "rejects bare Node.js built-in %s only in runtime sources",
    (specifier) => {
      const source = header + `import ${JSON.stringify(specifier)};`;
      expect(lint(source)).toEqual({
        status: 1,
        stdout: "",
        stderr: `imports.ts: ${nodeDiagnostic}\n`,
      });
      expect(lint(source, "imports.test.ts")).toEqual(success);
      expect(lint(source, join("testing", "helper.ts"))).toEqual(success);
    },
  );

  test.each([
    "adapter.ts",
    "testing-utils.ts",
    join("testing-utils", "adapter.ts"),
    "testing.ts",
    join("runtime", "testing", "adapter.ts"),
  ])("rejects Node.js dependencies in runtime source %s", (name) => {
    expect(lint(nodeSource, name)).toEqual({
      status: 1,
      stdout: "",
      stderr: `${name}: ${nodeDiagnostic}\n`,
    });
  });

  test.each([
    "adapter.test.ts",
    join("testing", "fake-helper.ts"),
    join("testing", "nested", "fake-helper.ts"),
  ])("allows Node.js dependencies in test source %s", (name) => {
    expect(lint(nodeSource, name)).toEqual(success);
    expect(
      lint(header + 'type Stats = import("node:fs").Stats;', name),
    ).toEqual(success);
    expect(lint(header + "void import(`node:fs`);", name)).toEqual(success);
    expect(lint(header + 'import fs = require("node:fs");', name)).toEqual(
      success,
    );
    expect(lint(header + 'require("node:fs");', name)).toEqual(success);
  });

  test("allows local imports, import-like text and computed specifiers", () => {
    const source = [
      'import "./local";',
      'import local = require("./local");',
      "namespace Alias { export const value = 1; }",
      "import alias = Alias;",
      'void import("./local");',
      'require("./local");',
      'loader.require("node:fs");',
      'require.resolve("node:fs");',
      "require(moduleName);",
      "require(`${moduleName}`);",
      "require();",
      `const call = 'require("node:fs")';`,
      'type Client = import("./index").SandRunClientOptions;',
      "// import { readFile } from 'node:fs';",
      "const example = 'import \"node:fs\";';",
      "const reExport = 'export * from \"node:fs\";';",
      'const moduleName = "node:fs";',
      "void import(moduleName);",
      "void import(`${moduleName}`);",
      "export { example };",
    ].join("\n");
    expect(lint(header + source)).toEqual(success);
  });

  test("still requires the SPDX header", () => {
    expect(lint('import "./local";')).toEqual({
      status: 1,
      stdout: "",
      stderr: "imports.ts: missing the Apache-2.0 SPDX header\n",
    });
  });
});

describe("sandrun-sdk lint console calls", () => {
  test.each([
    "export const value = 1;",
    '// console.log("line comment");',
    '/* console.log("block comment"); */',
    `const example = 'console.log("string");';`,
    'const example = `console.log("template");`;',
    "const method = console.log;",
  ])("allows %s", (source) => {
    expect(lint(header + source)).toEqual(success);
  });

  test.each([
    'console.log("message");',
    'console?.log?.("message");',
    'console["log"]("message");',
    'const example = `${console.log("interpolation")}`;',
  ])("rejects %s outside test files", (source) => {
    expect(lint(header + source)).toEqual({
      status: 1,
      stdout: "",
      stderr: "imports.ts: the SDK must not log through console\n",
    });
    expect(lint(header + source, "imports.test.ts")).toEqual(success);
  });
});

describe("sandrun-sdk lint module extensions", () => {
  test.each([".mts", ".cts", ".tsx", ".d.mts", ".d.cts"])(
    "checks %s sources like .ts sources",
    (extension) => {
      const name = `imports${extension}`;
      expect(lint(header + "export const a = 1;\n", name)).toEqual(success);
      expect(lint("export const a = 1;\n", name)).toEqual({
        status: 1,
        stdout: "",
        stderr: `${name}: missing the Apache-2.0 SPDX header\n`,
      });
      expect(lint(header + 'console.log("x");\n', name)).toEqual({
        status: 1,
        stdout: "",
        stderr: `${name}: the SDK must not log through console\n`,
      });
      expect(lint(nodeSource, name)).toEqual({
        status: 1,
        stdout: "",
        stderr: `${name}: ${nodeDiagnostic}\n`,
      });
      expect(lint(header + 'import fs = require("node:fs");\n', name)).toEqual({
        status: 1,
        stdout: "",
        stderr: `${name}: ${nodeDiagnostic}\n`,
      });
    },
  );

  test.each([
    "adapter.test.tsx",
    join("testing", "helper.mts"),
    join("testing", "helper.cts"),
    join("testing", "helper.tsx"),
  ])("allows Node.js dependencies in %s", (name) => {
    expect(lint(nodeSource, name)).toEqual(success);
  });

  test.each(["adapter.test.ts", "adapter.test.tsx"])(
    "allows console calls in %s",
    (name) => {
      expect(lint(header + 'console.log("x");\n', name)).toEqual(success);
    },
  );

  test.each(["adapter.test.mts", "adapter.test.cts"])(
    "rejects the unsupported test suffix of %s",
    (name) => {
      expect(lint(header + "void 0;\n", name)).toEqual({
        status: 1,
        stdout: "",
        stderr: `${name}: ${testSuffixDiagnostic}\n`,
      });
      expect(lint(header + "void 0;\n", join("nested", name))).toEqual({
        status: 1,
        stdout: "",
        stderr: `${join("nested", name)}: ${testSuffixDiagnostic}\n`,
      });
    },
  );

  test.each(["adapter.test.mts", "adapter.test.cts"])(
    "gives %s no test exemptions",
    (name) => {
      expect(lint(header + 'console.log("x");\n', name).stderr).toBe(
        `${name}: ${testSuffixDiagnostic}\n${name}: the SDK must not log through console\n`,
      );
      expect(lint(nodeSource, name).stderr).toBe(
        `${name}: ${testSuffixDiagnostic}\n${name}: ${nodeDiagnostic}\n`,
      );
    },
  );
});
