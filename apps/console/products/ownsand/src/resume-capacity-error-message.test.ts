// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import koreanMessages from "../i18n/messages/ko.json";
import { errorMessage } from "./format.ts";
import type { Text } from "./text.ts";

const korean: Pick<Text, "t"> = {
  t: (key) => koreanMessages[key],
};

describe("resume capacity errors", () => {
  test("shows the device resource shortage from the control plane", () => {
    const message =
      "the device has no free capacity to resume the sandbox: running sandboxes hold the memory capacity";

    expect(
      errorMessage(new ConnectError(message, Code.Unavailable), korean),
    ).toBe(message);
  });

  test("keeps an unrelated unavailable error as a localized service outage", () => {
    expect(
      errorMessage(
        new ConnectError("the server is restarting", Code.Unavailable),
        korean,
      ),
    ).toBe(koreanMessages["errors.unavailable"]);
  });
});
