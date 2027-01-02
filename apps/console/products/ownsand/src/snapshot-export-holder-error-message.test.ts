// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import koreanMessages from "../i18n/messages/ko.json";
import { errorMessage } from "./format.ts";
import type { Text } from "./text.ts";

const korean: Pick<Text, "t"> = {
  t: (key) => koreanMessages[key],
};

describe("snapshot export holder errors", () => {
  test("asks the user to reconnect a device holding the snapshot", () => {
    const error = new ConnectError(
      "no device that holds the snapshot has a live agent channel",
      Code.Unavailable,
    );

    expect(errorMessage(error, korean)).toBe(
      koreanMessages["errors.snapshotExportHolderOffline"],
    );
    expect(errorMessage(error, korean)).not.toBe(
      koreanMessages["errors.unavailable"],
    );
  });

  test("keeps an unknown unavailable error as a service outage", () => {
    expect(
      errorMessage(
        new ConnectError("the server is restarting", Code.Unavailable),
        korean,
      ),
    ).toBe(koreanMessages["errors.unavailable"]);
  });
});
