// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import test from "node:test";
import {
  GoModulePath,
  licenseZone,
  SpdxLicense,
} from "../../../scripts/ci/repository-rules.mjs";

for (const arch of ["amd64", "arm64"]) {
  test(`linux/${arch} Gateway links only Apache-2.0 repository packages`, () => {
    const packages = execFileSync(
      "go",
      [
        "list",
        "-mod=readonly",
        "-tags=timetzdata,gateway_console",
        "-deps",
        "-f",
        "{{if .Module}}{{if .Module.Main}}{{.ImportPath}}{{end}}{{end}}",
        "./oss/gateway/cmd/delino-gateway",
      ],
      {
        cwd: new URL("../../../", import.meta.url),
        encoding: "utf8",
        env: {
          ...process.env,
          GOWORK: "off",
          GOFLAGS: "",
          CGO_ENABLED: "0",
          GOOS: "linux",
          GOARCH: arch,
        },
      },
    )
      .trim()
      .split(/\r?\n/);
    const prefix = `${GoModulePath}/`;
    assert.ok(packages.includes(prefix + "oss/gateway"));
    for (const pkg of packages) {
      assert.ok(pkg.startsWith(prefix), pkg);
      assert.equal(
        licenseZone(pkg.slice(prefix.length) + "/"),
        SpdxLicense.Apache,
        pkg,
      );
    }
  });
}
