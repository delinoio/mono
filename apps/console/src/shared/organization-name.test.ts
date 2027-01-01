// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import {
  OrganizationNameError,
  organizationNameError,
  trimOrganizationName,
} from "./organization-name.ts";

test("trims organization names like the Accounts API", () => {
  expect(trimOrganizationName(" \t\u0085Studio\u00a0 ")).toBe("Studio");
  // Go's `strings.TrimSpace` keeps U+FEFF, though `String.prototype.trim` removes it.
  expect(trimOrganizationName("\uFEFFStudio")).toBe("\uFEFFStudio");
});

test("checks organization name length in Unicode code points", () => {
  expect(organizationNameError("😀".repeat(100))).toBeUndefined();
  expect(organizationNameError(` ${"😀".repeat(100)} `)).toBeUndefined();
  expect(organizationNameError("😀".repeat(101))).toBe(
    OrganizationNameError.TooLong,
  );
});

test("rejects names that are blank after trimming", () => {
  expect(organizationNameError("")).toBe(OrganizationNameError.Blank);
  expect(organizationNameError("   ")).toBe(OrganizationNameError.Blank);
  expect(organizationNameError("\u0085")).toBe(OrganizationNameError.Blank);
  expect(organizationNameError(" \t\u0085\u00a0 ")).toBe(
    OrganizationNameError.Blank,
  );
});
