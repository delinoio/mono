// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import koreanMessages from "../i18n/messages/ko.json";

// The translation tool translates each message separately, so it can pick
// another Korean word for "device". The console uses one word everywhere.
test('the Korean catalog uses one word, "기기", for a device', () => {
  const others = Object.entries(koreanMessages).filter(([, text]) =>
    /디바이스|장치/.test(text),
  );
  expect(others).toEqual([]);
});
