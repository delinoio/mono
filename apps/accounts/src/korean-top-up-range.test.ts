// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import ko from "../i18n/messages/ko.json";

// `에서` marks a place or a source. A range of amounts starts with `부터`.
test("Korean describes the top-up amount range with its start particle", () => {
  expect(ko["topUp.description"]).toContain("{min}부터 {max}까지");
});
