// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

const linoAndroid = new URL("../src-tauri/gen/android/", import.meta.url);
const delidevAndroid = new URL(
  "../../delidev/src-tauri/gen/android/",
  import.meta.url,
);

describe("Lino Android Gradle wrapper", () => {
  test("matches the DeliDev wrapper scripts and JAR byte for byte", () => {
    for (const path of [
      "gradlew",
      "gradlew.bat",
      "gradle/wrapper/gradle-wrapper.jar",
    ]) {
      expect(readFileSync(new URL(path, linoAndroid))).toEqual(
        readFileSync(new URL(path, delidevAndroid)),
      );
    }
  });

  test("pins the Gradle distribution to 9.9.4", () => {
    const properties = readFileSync(
      new URL("gradle/wrapper/gradle-wrapper.properties", linoAndroid),
      "utf8",
    );
    expect(properties).toContain(
      "distributionUrl=https\\://services.gradle.org/distributions/gradle-9.9.4-bin.zip",
    );
  });

  test("terminates after each Java error with one diagnostic", () => {
    const script = readFileSync(new URL("gradlew.bat", linoAndroid), "utf8");
    const terminatingBranches = script.match(
      /"%COMSPEC%" \/c exit 1\r?\ngoto exitWithErrorLevel/g,
    );

    expect(terminatingBranches).toHaveLength(2);
    expect(script.match(/^1>&2 echo ERROR: /gm)).toHaveLength(2);
  });
});
