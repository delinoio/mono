// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { localizeLinks, validateTranslation } from "./catalog.mjs";

const source = "[see [inner](/guide/)](/not`code`)";

test("a deactivated outer link destination protects its code span", () => {
  assert.throws(
    () => validateTranslation(source, source.replace("code", "changed"), true),
    /Translation changed protected code spans\./u,
  );
  validateTranslation(source, source.replace("see", "voir"), true);
  assert.equal(
    localizeLinks(source, "ko", "en"),
    "[see [inner](/ko/guide/)](/not`code`)",
  );
});

test("an image keeps its opener active around a nested link", () => {
  const image = "![see [inner](/guide/)](/img`code`.png)";
  assert.throws(
    () => validateTranslation(image, image.replace("(/img", "(/other"), true),
    /Translation changed protected links\./u,
  );
  validateTranslation(image, image.replace("see", "voir"), true);
  assert.equal(
    localizeLinks(image, "ko", "en"),
    "![see [inner](/ko/guide/)](/img`code`.png)",
  );
});
