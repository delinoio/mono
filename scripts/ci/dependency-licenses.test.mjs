// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  cargoDependencies,
  checkDependencies,
  classifyLicenseText,
  collectCargo,
  Ecosystem,
  goDependencies,
  isPermitted,
  manifestLicense,
  npmDependencies,
  parseExpression,
  Problem,
  registryLicense,
  validatePolicy,
} from "./dependency-licenses.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const apache = readFileSync(join(root, "LICENSE-APACHE"), "utf8");
const mit = `MIT License

Copyright (c) 2020 Example

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
`;
const bsd = (endorsement) => `Copyright 2009 The Example Authors.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.
2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.
${endorsement}
THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
`;
const bsd3 =
  bsd(`3. Neither the name of the copyright holder nor the names of its
   contributors may be used to endorse or promote products derived from this
   software without specific prior written permission.
`);

const dependency = (fields) => ({
  ecosystem: Ecosystem.Npm,
  name: "example",
  version: "1.0.0",
  license: "MIT",
  development: false,
  ...fields,
});
const exception = (fields) => ({
  ecosystem: Ecosystem.Npm,
  package: "example",
  licenses: ["MPL-2.0"],
  reason: "reviewed",
  ...fields,
});
const kinds = (dependencies, policy) =>
  checkDependencies(dependencies, {
    allowed: ["MIT", "Apache-2.0"],
    exceptions: [],
    ...policy,
  }).map(({ problem }) => problem);

test("SPDX expressions follow the operator precedence and WITH is one license", () => {
  const permitted = new Set(["MIT", "ISC", "Apache-2.0 WITH LLVM-exception"]);
  for (const [text, expected] of [
    ["MIT", true],
    ["mit", false],
    ["GPL-3.0-only", false],
    ["GPL-3.0-only OR MIT", true],
    ["GPL-3.0-only AND MIT", false],
    ["ISC AND MIT", true],
    // AND binds tighter than OR.
    ["MIT OR GPL-3.0-only AND ISC", true],
    ["(MIT OR GPL-3.0-only) AND ISC", true],
    ["(MIT OR ISC) AND GPL-3.0-only", false],
    ["GPL-3.0-only AND ISC OR GPL-2.0-only", false],
    // An exception neither permits nor inherits the plain license.
    ["Apache-2.0 WITH LLVM-exception", true],
    ["Apache-2.0", false],
    ["MIT WITH Unknown-exception", false],
    ["Apache-2.0 WITH LLVM-exception AND MIT", true],
    ["MIT+", false],
  ]) {
    assert.equal(isPermitted(parseExpression(text), permitted), expected, text);
  }
  for (const text of [
    "",
    "MIT ISC",
    "MIT OR",
    "OR MIT",
    "(MIT",
    "MIT)",
    "()",
    "MIT WITH",
    "MIT or ISC",
    "MIT/ISC",
    "SEE LICENSE IN LICENSE.md",
  ]) {
    assert.throws(() => parseExpression(text), /not an SPDX/, text);
  }
});

test("a license outside the allowlist fails and names the dependency", () => {
  assert.deepEqual(kinds([dependency()]), []);
  assert.deepEqual(
    checkDependencies([dependency({ license: "MIT AND AGPL-3.0-only" })], {
      allowed: ["MIT"],
      exceptions: [],
    }),
    [
      {
        problem: Problem.Denied,
        ecosystem: Ecosystem.Npm,
        package: "example@1.0.0",
        license: "MIT AND AGPL-3.0-only",
        use: "production",
      },
    ],
  );
});

test("a missing or unreadable license fails without a reviewed exception", () => {
  for (const license of [
    null,
    "SEE LICENSE IN LICENSE.md",
    "LicenseRef-0123456789abcdef",
  ]) {
    assert.deepEqual(kinds([dependency({ license })]), [Problem.Undetermined]);
  }
  assert.deepEqual(kinds([dependency({ license: "UNLICENSED" })]), [
    Problem.Denied,
  ]);
  assert.deepEqual(
    kinds([dependency({ license: null })], {
      exceptions: [exception({ licenses: ["NOASSERTION"] })],
    }),
    [],
  );
});

test("an exception permits its licenses for its package only", () => {
  const license = "MPL-2.0";
  const exceptions = [exception()];
  assert.deepEqual(kinds([dependency({ license })], { exceptions }), []);
  for (const other of [
    { name: "example-other" },
    { ecosystem: Ecosystem.Cargo },
    { license: "MPL-2.0 AND GPL-3.0-only" },
  ]) {
    assert.deepEqual(
      kinds([dependency({ license }), dependency({ license, ...other })], {
        exceptions,
      }),
      [Problem.Denied],
    );
  }
  const family = [exception({ package: "@img/lib-*" })];
  for (const [name, expected] of [
    ["@img/lib-linux-x64", []],
    ["@img/other", [Problem.Denied, Problem.StaleException]],
  ]) {
    assert.deepEqual(
      kinds([dependency({ name, license })], { exceptions: family }),
      expected,
    );
  }
});

test("an exception that no dependency needs fails", () => {
  const exceptions = [exception()];
  assert.deepEqual(kinds([], { exceptions }), [Problem.StaleException]);
  // The package now has a license on the allowlist.
  assert.deepEqual(kinds([dependency()], { exceptions }), [
    Problem.StaleException,
  ]);
});

test("an exception that others replace fails", () => {
  const stale = (license, exceptions) =>
    checkDependencies([dependency({ name: "example-linux", license })], {
      allowed: ["MIT"],
      exceptions,
    }).map((problem) => [problem.problem, problem.package]);
  const family = (licenses) => exception({ package: "example-*", licenses });
  const linux = exception({ package: "example-linux" });
  const familyIsStale = [[Problem.StaleException, "example-*"]];
  // The exception for the family matches, but it does not permit the license.
  assert.deepEqual(
    stale("MPL-2.0", [family(["GPL-3.0-only"]), linux]),
    familyIsStale,
  );
  // Only one of two equal permissions is necessary.
  assert.deepEqual(
    stale("MPL-2.0", [family(["MPL-2.0"]), linux]),
    familyIsStale,
  );
  assert.deepEqual(
    stale("MPL-2.0 OR GPL-3.0-only", [family(["GPL-3.0-only"]), linux]),
    familyIsStale,
  );
  // Both are necessary.
  assert.deepEqual(
    stale("MPL-2.0 AND GPL-3.0-only", [family(["GPL-3.0-only"]), linux]),
    [],
  );
});

test("a development-only exception does not permit a production use", () => {
  const license = "LGPL-3.0-or-later";
  const exceptions = [
    exception({ licenses: [license], developmentOnly: true }),
  ];
  const development = dependency({ license, development: true });
  assert.deepEqual(kinds([development], { exceptions }), []);
  assert.deepEqual(
    kinds([development, dependency({ license, version: "2.0.0" })], {
      exceptions,
    }),
    [Problem.Denied],
  );
});

test("the policy rejects entries that permit more than they show", () => {
  const check = (policy) =>
    validatePolicy({ allowed: ["MIT"], exceptions: [], ...policy });
  check({ exceptions: [exception()] });
  for (const [policy, message] of [
    [{ allowed: ["MPL-2.0"] }, /needs an exception for each package/],
    [{ allowed: ["NOASSERTION"] }, /needs an exception for each package/],
    [{ allowed: ["MIT OR ISC"] }, /must be a single license/],
    [{ allow: [] }, /unknown field "allow"/],
    ...[
      [{ reason: " " }, /needs a reason/],
      [{ licenses: [] }, /names no license/],
      [{ package: "*" }, /needs a package name/],
      [{ package: "a*b" }, /needs a package name/],
      [{ ecosystem: "pip" }, /unknown ecosystem/],
      [{ devOnly: true }, /unknown field "devOnly"/],
      [{ developmentOnly: false }, /can only be true/],
      [{ ecosystem: Ecosystem.Go, developmentOnly: true }, /for npm packages/],
    ].map(([fields, expected]) => [
      { exceptions: [exception(fields)] },
      expected,
    ]),
    [{ exceptions: [exception(), exception()] }, /listed twice/],
  ]) {
    assert.throws(() => check(policy), message);
  }
});

test("npm dependencies are independent of the host and split by use", async () => {
  const lockfile = {
    importers: {
      ".": { devDependencies: { tool: { version: "1.0.0" } } },
      "apps/a": {
        dependencies: {
          "@scope/lib": { version: "2.0.0(peer@1.0.0)" },
          alias: { version: "real@3.0.0" },
          "@delino/ui": { version: "link:../../packages/ui" },
        },
      },
    },
    packages: {
      "tool@1.0.0": {},
      "native-linux@1.0.0": { os: ["linux"] },
      "native-win32@1.0.0": { os: ["win32"] },
      "@scope/lib@2.0.0": {},
      "peer@1.0.0": {},
      "real@3.0.0": {},
    },
    snapshots: {
      "tool@1.0.0": { optionalDependencies: { "native-linux": "1.0.0" } },
      "native-linux@1.0.0": { optional: true },
      "native-win32@1.0.0": { optional: true },
      "@scope/lib@2.0.0(peer@1.0.0)": {
        dependencies: { peer: "1.0.0" },
        optionalDependencies: { "native-win32": "1.0.0" },
      },
      // A cycle ends.
      "peer@1.0.0": {
        dependencies: { "@scope/lib": "2.0.0(peer@1.0.0)" },
      },
      "real@3.0.0": {},
    },
  };
  const packages = {
    tool: ["1.0.0", "MIT", true],
    "native-linux": ["1.0.0", "LGPL-3.0-only", true],
    "native-win32": ["1.0.0", "GPL-3.0-only", false],
    "@scope/lib": ["2.0.0", "MIT", false],
    peer: ["1.0.0", null, false],
    real: ["3.0.0", "MIT", false],
  };
  const expected = Object.entries(packages).map(
    ([name, [version, license, development]]) =>
      dependency({ name, version, license, development }),
  );
  // Linux and Windows install different platform packages.
  for (const missing of ["native-linux", "native-win32"]) {
    const installed = new Map(
      Object.entries(packages)
        .filter(([name]) => name !== missing)
        .map(([name, [version, license]]) => [`${name}@${version}`, license]),
    );
    const looked = [];
    const actual = await npmDependencies(lockfile, installed, async (name) => {
      looked.push(name);
      return packages[name][1];
    });
    const byName = (a, b) => (a.name < b.name ? -1 : 1);
    assert.deepEqual(actual.sort(byName), [...expected].sort(byName));
    assert.deepEqual(looked, [missing]);
  }
  delete lockfile.snapshots["peer@1.0.0"];
  await assert.rejects(
    npmDependencies(lockfile, new Map(), async () => null),
    /peer/,
  );
});

test("package manifests declare their license in the current and old forms", () => {
  for (const [manifest, expected] of [
    [{ license: "MIT OR ISC" }, "MIT OR ISC"],
    [{ license: { type: "MIT", url: "https://example.com" } }, "MIT"],
    [{ licenses: [{ type: "MIT" }] }, "MIT"],
    [{ licenses: [{ type: "MIT" }, { type: "GPL" }] }, "MIT AND GPL"],
    [{ licenses: ["MIT OR ISC"] }, "MIT OR ISC"],
    // Each entry stays one operand of the AND.
    [
      { licenses: [{ type: "MIT OR ISC" }, "GPL-3.0-only"] },
      "(MIT OR ISC) AND GPL-3.0-only",
    ],
    [{ licenses: [] }, null],
    [{}, null],
  ]) {
    assert.equal(manifestLicense(manifest), expected);
  }
  const license = manifestLicense({ licenses: ["MIT OR ISC", "GPL-3.0-only"] });
  assert.deepEqual(kinds([dependency({ license })]), [Problem.Denied]);
});

test("the registry lookup retries and reports the package that fails", async () => {
  const urls = [];
  const license = await registryLicense("@scope/a", "1.0.0", async (url) => {
    urls.push(url);
    return urls.length === 1
      ? { ok: false, status: 503 }
      : { ok: true, json: async () => ({ license: { type: "MIT" } }) };
  });
  assert.equal(license, "MIT");
  assert.deepEqual(
    urls,
    Array(2).fill("https://registry.npmjs.org/@scope%2fa/1.0.0"),
  );
  assert.equal(
    await registryLicense("a", "1.0.0", async () => ({
      ok: true,
      json: async () => ({}),
    })),
    null,
  );
});

test("license texts are recognized only as a whole", () => {
  assert.deepEqual(classifyLicenseText(mit), ["MIT"]);
  assert.deepEqual(classifyLicenseText(mit.replaceAll("\n", "\r\n")), ["MIT"]);
  assert.deepEqual(classifyLicenseText(apache), ["Apache-2.0"]);
  assert.deepEqual(classifyLicenseText(bsd3), ["BSD-3-Clause"]);
  assert.deepEqual(classifyLicenseText(bsd("")), ["BSD-2-Clause"]);
  assert.deepEqual(classifyLicenseText(`${apache}\n${mit}\n${bsd3}`), [
    "Apache-2.0",
    "MIT",
    "BSD-3-Clause",
  ]);
  const unknown = [
    "",
    "GNU GENERAL PUBLIC LICENSE Version 3",
    `${mit}\nThe Commons Clause applies.`,
    mit.replace("sublicense, ", ""),
    mit.replace("2020 Example", "2020 Example, licensed under the GPL"),
  ].map((text) => classifyLicenseText(text));
  for (const licenses of unknown) {
    assert.equal(licenses.length, 1);
    assert.match(licenses[0], /^LicenseRef-[0-9a-f]{16}$/);
  }
  // An exception for one text does not permit another text.
  assert.equal(new Set(unknown.flat()).size, unknown.length);
});

test("a copyright line is ignored only when it names nothing but the holder", () => {
  const classify = (line) =>
    classifyLicenseText(mit.replace("Copyright (c) 2020 Example", line));
  for (const line of [
    "Copyright (c) 2020 Example. All rights reserved.",
    "Copyright © fsnotify Authors. All rights reserved.",
    "Copyright (c) 2018 ",
    "Copyright (c) <year> <copyright holders>",
    "   Copyright 2016-2017 The New York Times Company",
    "Copyright (c) 2009,2014 Google Inc. All rights reserved.",
    "Copyright (c) 2019 Functional Software, Inc. dba Sentry",
    "Copyright (c) 2024-2025 Model Context Protocol a Series of LF Projects, LLC.",
    "Copyright (c) 2026 The Pion community <https://pion.ly>",
    "Copyright (c) 2013, Georg Reinke (<guelfey at gmail dot com>), Google",
    "Copyright 2025 - The go-yaml Project Contributors",
    "Copyright (c) 2016 the quic-go authors & Google, Inc.",
    "Copyright (c) 2016 Felix Geisendörfer (felix@debuggable.com)",
    "Copyright (c) 2015-present Peter Kieltyka (https://github.com/pkieltyka), Google Inc.",
    "Copyright (c) 2009, The Go Authors. Extensions copyright (c) 2011, Miek Gieben. ",
    "Modified work Copyright (c) 2021 Michael Fridman, Vojtech Vitek",
    "Extensions of the original work are copyright (c) 2011 Miek Gieben",
  ]) {
    assert.deepEqual(classify(line), ["MIT"], line);
  }
  for (const line of [
    "Copyright (c) 2020 Example. For non-commercial use only.",
    "Copyright (c) 2020 Example. All rights reserved. Not for resale.",
    "Copyright (c) 2020 Example, for academics",
    "Copyright (c) 2020 Example - Internal Copy",
    "Copyright (c) 2020 Example. Resale Needs Consent.",
    "Copyright (c) 2020 EXAMPLE NON-COMMERCIAL USE ONLY",
    "Copyright (c) 2020 Example <non-commercial>",
    "Not for resale. Copyright (c) 2020 Example",
    "Copyright (c) 2020 Example. Extensions copyright (c) 2021 Other, for academics",
  ]) {
    assert.match(classify(line).join(), /^LicenseRef-[0-9a-f]{16}$/, line);
  }
});

test("Go modules combine the license files of their linked packages", (t) => {
  const vendor = mkdtempSync(join(tmpdir(), "dependency-licenses-test-"));
  t.after(() => rmSync(vendor, { recursive: true, force: true }));
  const files = {
    "modules.txt": [
      "# example.com/a v1.0.0",
      "## explicit; go 1.26",
      "example.com/a/x/y",
      "# example.com/a/nested v1.1.0 => example.com/fork v1.2.0",
      "example.com/a/nested",
      "# example.com/unlinked v1.0.0",
      "## explicit",
      "# example.com/none v0.1.0",
      "example.com/none",
      "# example.com/unlinked => example.com/other v1.0.0",
      "",
    ].join("\n"),
    "example.com/a/LICENSE": apache,
    "example.com/a/x/LICENSE.txt": bsd3,
    "example.com/a/x/y/license.go": "package y",
    "example.com/a/nested/COPYING": "Other terms",
    "example.com/none/none.go": "package none",
  };
  for (const [path, content] of Object.entries(files)) {
    mkdirSync(dirname(join(vendor, path)), { recursive: true });
    writeFileSync(join(vendor, path), content);
  }
  const [a, nested, none, ...others] = goDependencies(vendor);
  assert.deepEqual(
    a,
    dependency({
      ecosystem: Ecosystem.Go,
      name: "example.com/a",
      version: "v1.0.0",
      license: "Apache-2.0 AND BSD-3-Clause",
    }),
  );
  assert.equal(nested.version, "v1.1.0");
  assert.match(nested.license, /^LicenseRef-/);
  assert.equal(
    nested.detail,
    "unrecognized text in example.com/a/nested/COPYING",
  );
  assert.equal(none.license, null);
  assert.deepEqual(others, []);
});

test("Cargo dependencies exclude workspace members and accept the old separator", () => {
  const metadata = {
    workspace_members: ["path+file:///app#1.0.0"],
    packages: [
      { id: "path+file:///app#1.0.0", name: "app", version: "1.0.0" },
      { id: "a", name: "a", version: "1.0.0", license: "GPL-3.0 / MIT" },
      { id: "b", name: "b", version: "1.0.0", license: null },
    ],
  };
  const dependencies = cargoDependencies(metadata);
  assert.deepEqual(
    dependencies.map(({ name, license }) => [name, license]),
    [
      ["a", "GPL-3.0  OR  MIT"],
      ["b", null],
    ],
  );
  assert.deepEqual(kinds(dependencies), [Problem.Undetermined]);
});

test("Cargo dependencies include those of features that are off by default", (t) => {
  const workspace = mkdtempSync(join(tmpdir(), "dependency-licenses-test-"));
  t.after(() => rmSync(workspace, { recursive: true, force: true }));
  const files = {
    "Cargo.toml": `[workspace]
members = ["app"]
exclude = ["extra"]
resolver = "2"
`,
    "Cargo.lock": `version = 3

[[package]]
name = "app"
version = "1.0.0"
dependencies = ["extra"]

[[package]]
name = "extra"
version = "1.0.0"
`,
    "app/Cargo.toml": `[package]
name = "app"
version = "1.0.0"

[dependencies]
extra = { path = "../extra", optional = true }
`,
    "app/src/lib.rs": "",
    "extra/Cargo.toml": `[package]
name = "extra"
version = "1.0.0"
license = "GPL-3.0-only"
`,
    "extra/src/lib.rs": "",
  };
  for (const [path, content] of Object.entries(files)) {
    mkdirSync(dirname(join(workspace, path)), { recursive: true });
    writeFileSync(join(workspace, path), content);
  }
  assert.deepEqual(collectCargo(workspace), [
    dependency({
      ecosystem: Ecosystem.Cargo,
      name: "extra",
      license: "GPL-3.0-only",
    }),
  ]);
});

test("the repository policy is valid", () => {
  validatePolicy(
    JSON.parse(
      readFileSync(join(root, "scripts/ci/dependency-licenses.json"), "utf8"),
    ),
  );
});
