// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, test } from "@rstest/core";

const script = fileURLToPath(new URL("../scripts/lint.mjs", import.meta.url));
const header = "// SPDX-License-Identifier: Apache-2.0";
const roots: string[] = [];

afterEach(() => {
  for (const root of roots.splice(0)) {
    rmSync(root, { recursive: true, force: true });
  }
});

// Lints a fixture source tree with the real lint script.
function lint(files: Record<string, string>) {
  const root = mkdtempSync(join(tmpdir(), "ownsand-sdk-lint-"));
  roots.push(root);
  for (const [name, content] of Object.entries(files)) {
    const path = join(root, name);
    mkdirSync(join(path, ".."), { recursive: true });
    // Write bytes as given: no newline translation happens.
    writeFileSync(path, content);
  }
  const result = spawnSync(process.execPath, [script, root], {
    encoding: "utf8",
  });
  return {
    status: result.status,
    stderr: result.stderr,
    stdout: result.stdout,
  };
}

describe("ownsand-sdk lint SPDX header", () => {
  test("accepts an LF-terminated header", () => {
    const result = lint({ "a.ts": `${header}\nexport const a = 1;\n` });
    expect(result.status).toBe(0);
  });

  test("accepts a CRLF-terminated header", () => {
    const result = lint({ "a.ts": `${header}\r\nexport const a = 1;\r\n` });
    expect(result.status).toBe(0);
  });

  test("rejects a missing header", () => {
    const result = lint({ "a.ts": "export const a = 1;\n" });
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("a.ts: missing the Apache-2.0 SPDX header");
  });

  test("rejects a different license identifier", () => {
    const result = lint({
      "a.ts": "// SPDX-License-Identifier: MIT\nexport const a = 1;\n",
    });
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("missing the Apache-2.0 SPDX header");
  });

  test("rejects a header with trailing text", () => {
    const result = lint({
      "a.ts": `${header} extra\r\nexport const a = 1;\r\n`,
    });
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("missing the Apache-2.0 SPDX header");
  });

  test("rejects a header without a line terminator", () => {
    const result = lint({ "a.ts": header });
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("missing the Apache-2.0 SPDX header");
  });

  test("still rejects console use and servers imports in CRLF sources", () => {
    const result = lint({
      "a.ts": `${header}\r\nconsole.log("x");\r\n`,
      "b.ts": `${header}\r\nimport x from "../../../servers/x";\r\n`,
    });
    expect(result.status).toBe(1);
    expect(result.stderr).toContain(
      "a.ts: the SDK must not log through console",
    );
    expect(result.stderr).toContain(
      "b.ts: the SDK must not import from servers/",
    );
    expect(result.stderr).not.toContain("SPDX");
  });
});

describe("ownsand-sdk lint server imports", () => {
  test.each([
    'import x from "../../../servers/x";',
    'import "../../../servers/x";',
    'void import("../../../servers/x");',
    'export { x } from "../../../servers/x";',
    "void import(`../../../servers/x`);",
    'void import("../../../packages/../servers/x", {});',
    'export type Example = import("../../../servers/x").Example;',
    'export type Example = typeof import("../../../servers/x");',
    'import x = require("../../../servers/x");',
    'export import x = require("../../../servers/x");',
    'require("../../../servers/x");',
    'const x = require("../../../servers/x");',
    "require(`../../../servers/x`);",
    '(require)("../../../servers/x");',
  ])("rejects %s", (source) => {
    const result = lint({ "a.ts": `${header}\n${source}\n` });
    expect(result.status).toBe(1);
    expect(result.stderr).toBe("a.ts: the SDK must not import from servers/\n");
  });

  test.each([
    'import "../../../../servers/x";',
    'export type Example = import("../../../../servers/x").Example;',
  ])("rejects %s in a nested source file", (source) => {
    const result = lint({
      "nested/a.ts": `${header}\n${source}\n`,
    });
    expect(result.status).toBe(1);
    expect(result.stderr).toBe(
      `${join("nested", "a.ts")}: the SDK must not import from servers/\n`,
    );
  });

  test.each([
    'import x from "./local";',
    'import x = require("./local.ts");',
    "import x = Namespace.member;",
    'import "./local";',
    'void import("./local");',
    'const x = require("./local");',
    'const x = loader.require("../../../servers/x");',
    "require(`../../../servers/${name}`);",
    'export type Example = import("./local").Example;',
    'import x from "./servers/local";',
    '// import x from "../../../servers/x";',
    '/* import "../../../servers/x"; void import("../../../servers/x"); */',
    "const example = 'import x from \"../../../servers/x\";';",
    'const example = `void import("../../../servers/x");`;',
    "void import(`../../../servers/${name}`);",
  ])("allows %s", (source) => {
    const result = lint({ "a.ts": `${header}\n${source}\n` });
    expect(result.status).toBe(0);
    expect(result.stderr).toBe("");
  });
});

describe("ownsand-sdk lint console calls", () => {
  test.each([
    "export const value = 1;",
    '// console.log("line comment");',
    '/* console.log("block comment"); */',
    `const example = 'console.log("string");';`,
    'const example = `console.log("template");`;',
    "const method = console.log;",
  ])("allows %s", (source) => {
    const result = lint({ "a.ts": `${header}\n${source}\n` });
    expect(result.status).toBe(0);
    expect(result.stderr).toBe("");
  });

  test.each([
    'console.log("message");',
    'console?.log?.("message");',
    'console["log"]("message");',
    'const example = `${console.log("interpolation")}`;',
  ])("rejects %s outside test files", (source) => {
    const content = `${header}\n${source}\n`;
    const result = lint({ "a.ts": content });
    expect(result.status).toBe(1);
    expect(result.stderr).toBe("a.ts: the SDK must not log through console\n");
    expect(lint({ "a.test.ts": content }).status).toBe(0);
  });
});

describe("ownsand-sdk lint module extensions", () => {
  test("checks console calls and server imports inside JSX expressions", () => {
    const result = lint({
      "a.tsx":
        'export const a = <div>{console.log("x")}{import("../../../servers/x")}</div>;\n',
    });
    expect(result.status).toBe(1);
    expect(result.stderr).toBe(
      "a.tsx: missing the Apache-2.0 SPDX header\n" +
        "a.tsx: the SDK must not log through console\n" +
        "a.tsx: the SDK must not import from servers/\n",
    );
  });

  test("accepts valid TSX and ordinary test files", () => {
    const result = lint({
      "a.tsx": `${header}\nexport const a = <div>console.log("text")</div>;\n`,
      "b.test.ts": `${header}\nconsole.log("x");\n`,
    });
    expect(result.status).toBe(0);
    expect(result.stderr).toBe("");
  });

  test.each([".mts", ".cts", ".d.mts", ".d.cts"])(
    "checks %s sources like .ts sources",
    (extension) => {
      const name = `a${extension}`;
      expect(lint({ [name]: `${header}\nexport const a = 1;\n` }).status).toBe(
        0,
      );
      const missing = lint({ [name]: "export const a = 1;\n" });
      expect(missing.status).toBe(1);
      expect(missing.stderr).toBe(
        `${name}: missing the Apache-2.0 SPDX header\n`,
      );
      const logging = lint({ [name]: `${header}\nconsole.log("x");\n` });
      expect(logging.status).toBe(1);
      expect(logging.stderr).toBe(
        `${name}: the SDK must not log through console\n`,
      );
      const servers = lint({
        [name]: `${header}\nimport x from "../../../servers/x";\n`,
      });
      expect(servers.status).toBe(1);
      expect(servers.stderr).toBe(
        `${name}: the SDK must not import from servers/\n`,
      );
      const required = lint({
        [name]: `${header}\nconst x = require("../../../servers/x");\n`,
      });
      expect(required.status).toBe(1);
      expect(required.stderr).toBe(servers.stderr);
    },
  );

  test.each([".test.mts", ".test.cts", ".test.tsx"])(
    "rejects %s files, which Rstest does not run",
    (extension) => {
      const name = join("nested", `a${extension}`);
      const hint = `${name}: Rstest does not run this test suffix; rename the file to use the .test.ts suffix\n`;
      const quiet = lint({ [name]: `${header}\nexport const a = 1;\n` });
      expect(quiet.status).toBe(1);
      expect(quiet.stderr).toBe(hint);
      // The unsupported suffix gets no console exemption either.
      const logging = lint({ [name]: `${header}\nconsole.log("x");\n` });
      expect(logging.status).toBe(1);
      expect(logging.stderr).toBe(
        `${hint}${name}: the SDK must not log through console\n`,
      );
    },
  );
});
