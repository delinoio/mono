// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { expect, test } from "@rstest/core";
import manifest from "../package.json";
import tauri from "../src-tauri/tauri.conf.json";

test("Lino has its own native release and Google Play application ID", () => {
  expect(manifest.name).toBe("@apps/lino");
  expect(manifest.deploy.target).toBe("native-app");
  expect(typeof manifest.deploy.googlePlay).toBe("boolean");
  const gradle = readFileSync(
    new URL("../src-tauri/gen/android/app/build.gradle.kts", import.meta.url),
    "utf8",
  );
  expect(tauri.identifier).toBe("io.delino.lino");
  expect(gradle).toContain(`applicationId = "${tauri.identifier}"`);
});
