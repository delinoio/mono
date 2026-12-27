// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  BillingReason,
  ErrorDetailSchema,
} from "@delino/ownsand-protos/v1/common_pb";
import { describe, expect, test } from "@rstest/core";
import koreanMessages from "../i18n/messages/ko.json";
import { ACCOUNTS_URL } from "./config.ts";
import { errorMessage } from "./format.ts";
import type { Text } from "./text.ts";

const SERVER_TEXT = "the message of the control plane";

const billingError = (billingReason: BillingReason, message = SERVER_TEXT) =>
  new ConnectError(message, Code.ResourceExhausted, undefined, [
    { desc: ErrorDetailSchema, value: { billingReason } },
  ]);

/** Looks up Korean messages like the i18n runtime does. */
const korean: Pick<Text, "t"> = {
  t: (key, params) =>
    koreanMessages[key].replace(/\{(\w+)\}/g, (_, name: string) =>
      String(params?.[name]),
    ),
};

const KNOWN = [
  [
    BillingReason.ACCOUNT_REQUIRED,
    `No billing account is linked to this organization. The organization owner must link one in Settings. Manage billing at ${ACCOUNTS_URL}.`,
    "errors.billingAccountRequired",
  ],
  [
    BillingReason.BLOCKED,
    `The linked billing account has no active subscription or no balance. Manage billing at ${ACCOUNTS_URL}.`,
    "errors.billingBlocked",
  ],
  [
    BillingReason.SUSPENDED,
    `This organization is suspended because billing stayed blocked for 3 days. Manage billing at ${ACCOUNTS_URL}.`,
    "errors.billingSuspended",
  ],
] as const;

describe("the message of a billing error", () => {
  test.each(KNOWN)(
    "reason %i uses the catalog text of the language",
    (reason, english, key) => {
      expect(errorMessage(billingError(reason))).toBe(english);
      expect(errorMessage(billingError(reason), korean)).toBe(
        koreanMessages[key].replace("{url}", ACCOUNTS_URL),
      );
    },
  );

  test("an unknown reason shows the general billing text of the language", () => {
    const unknown = 99 as BillingReason;
    for (const message of [SERVER_TEXT, ""]) {
      expect(errorMessage(billingError(unknown, message), korean)).toBe(
        koreanMessages["errors.billing"].replace("{url}", ACCOUNTS_URL),
      );
      expect(errorMessage(billingError(unknown, message))).not.toContain(
        SERVER_TEXT,
      );
    }
  });

  test("a resource-exhausted error without a billing reason keeps its own text", () => {
    expect(
      errorMessage(
        new ConnectError(SERVER_TEXT, Code.ResourceExhausted),
        korean,
      ),
    ).toBe(koreanMessages["errors.resourceExhausted"]);
  });

  test("a validation error keeps the server message", () => {
    expect(
      errorMessage(new ConnectError(SERVER_TEXT, Code.InvalidArgument), korean),
    ).toBe(SERVER_TEXT);
  });
});
