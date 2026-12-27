// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import glossary from "../../../packages/delino-i18n/cli/glossary.json";
import de from "../i18n/messages/de.json";

// The glossary check reads only `avoid` words, and "Admin" cannot be one because
// it is a prefix of the correct term, so the catalog needs its own assertion.
test("German names the admin role with the glossary term", () => {
  const term = glossary.find((entry) => entry.id === "admin")?.terms.de;

  expect(term).toBeDefined();
  expect(de.admin).toBe(term);
  expect(de.transferDescription).toContain(term);
  expect(de.permissionsDescription).toContain(term);
});
