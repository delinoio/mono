// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { Translator } from "delino-i18n";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import { errorMessage } from "./format.ts";
import type { MessageKey } from "./text.ts";
import { setupBillingTest } from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n } from "./testing/render.tsx";

setupBillingTest();

const LANGUAGES = [
  { lang: "en", messages: en },
  { lang: "de", messages: de },
] as const;

const CODES = [
  {
    codeName: "InvalidArgument",
    code: Code.InvalidArgument,
    key: "errors.invalidRequest",
  },
  {
    codeName: "FailedPrecondition",
    code: Code.FailedPrecondition,
    key: "errors.invalidRequest",
  },
] as const;

const MESSAGES = [
  { caseName: "four spaces", message: "    ", readable: false },
  { caseName: "tabs and newlines", message: "\t\n", readable: false },
  { caseName: "empty", message: "", readable: false },
  {
    caseName: "readable",
    message: "page_size must not be negative",
    readable: true,
  },
] as const;

test.each(
  LANGUAGES.flatMap((language) =>
    CODES.flatMap((code) =>
      MESSAGES.map((entry) => ({
        lang: language.lang,
        messages: language.messages,
        ...code,
        ...entry,
      })),
    ),
  ),
)(
  "GetBillingAccount $codeName in $lang with $caseName message",
  async ({ lang, messages, code, key, message, readable }) => {
    window.localStorage.setItem(
      "delino.language.selection",
      JSON.stringify({ lang, generation: 1 }),
    );
    const api = createFakeApi();
    api.accountPreferences.language = lang;
    api.failNext.set("GetBillingAccount", new ConnectError(message, code));
    await renderAppWithI18n(`/billing/${ACCOUNT_ID}`, { api });

    const expected = readable ? message : messages[key];
    const explanation = await screen.findByText(expected, { selector: "p" });
    const alert = explanation.closest('[role="alert"]');
    expect(alert).not.toBeNull();
    expect(explanation.textContent).toBe(expected);
    expect(explanation.textContent!.trim()).not.toBe("");
    expect(
      within(alert as HTMLElement).getByRole("button", {
        name: messages["common.tryAgain"],
      }),
    ).toBeTruthy();
  },
);

describe("errorMessage for a server message with no readable content", () => {
  const CODES = [
    { code: Code.PermissionDenied, key: "errors.permissionDenied" },
    { code: Code.AlreadyExists, key: "errors.alreadyExists" },
    { code: Code.InvalidArgument, key: "errors.invalidRequest" },
    { code: Code.FailedPrecondition, key: "errors.invalidRequest" },
  ] as const;

  test.each(LANGUAGES)(
    "falls back to the localized text in $lang",
    ({ lang, messages }) => {
      const text = new Translator<MessageKey>(lang, messages, en);
      for (const { code, key } of CODES) {
        for (const message of ["    ", "\t\n\r"]) {
          expect(errorMessage(new ConnectError(message, code), text)).toBe(
            messages[key],
          );
        }
        expect(
          errorMessage(new ConnectError("  keep this text  ", code), text),
        ).toBe("  keep this text  ");
      }
    },
  );
});
