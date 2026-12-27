// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from "@rstest/core";
import { loadPushCatalogs } from "./push-catalogs.ts";
import { pushTitle } from "./push-copy.ts";

const catalogs = loadPushCatalogs(
  [{ lang: "en" }, { lang: "ko" }],
  new URL("../i18n/messages/", import.meta.url),
);

describe("push title", () => {
  it("localizes the title of an unlabeled notification", () => {
    expect(pushTitle(undefined, catalogs.ko)).toBe("제목 없는 세션");
    expect(pushTitle("", catalogs.ko)).toBe("제목 없는 세션");
    expect(pushTitle(undefined, catalogs.en)).toBe("Untitled session");
  });

  it("treats a non-string label as unlabeled", () => {
    expect(pushTitle(null, catalogs.ko)).toBe("제목 없는 세션");
    expect(pushTitle(42, catalogs.ko)).toBe("제목 없는 세션");
  });

  it("keeps a user label, even one equal to the English generated text", () => {
    expect(pushTitle("Untitled session", catalogs.ko)).toBe("Untitled session");
    expect(pushTitle("Fix build", catalogs.ko)).toBe("Fix build");
  });
});
