// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { createI18n } from "delino-i18n/react";
import registry from "../i18n/locales.json";
import source from "../i18n/messages/en.json";
import { ConsoleTopBar } from "./Shell.tsx";
import { I18nProvider } from "./i18n.ts";

let rejectJapanese: ((error: Error) => void) | undefined;

rs.mock("./i18n.ts", () =>
  createI18n({
    registry,
    source,
    storageKey: "delino.language",
    load: (lang) =>
      lang === "ja"
        ? new Promise((_, reject) => {
            rejectJapanese = reject;
          })
        : Promise.reject(new Error(`no catalog for ${lang}`)),
  }),
);

afterEach(() => {
  cleanup();
  rejectJapanese = undefined;
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

test("keeps a failed language notice after the compact account drawer closes", async () => {
  using _matchMedia = rs
    .spyOn(window, "matchMedia")
    .mockImplementation((query) => ({
      matches: query === "(max-width: 900px)",
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }));

  render(
    <I18nProvider initial={{ lang: "en", messages: source }}>
      <ConsoleTopBar showAccountActions onSignOut={() => {}} minimal />
    </I18nProvider>,
  );

  fireEvent.click(screen.getByRole("button", { name: source.accountMenu }));
  await screen.findByRole("button", { name: source.cancel });
  fireEvent.click(screen.getByRole("combobox", { name: source.language }));
  fireEvent.click(await screen.findByRole("option", { name: "日本語" }));
  expect(rejectJapanese).toBeTypeOf("function");

  fireEvent.click(screen.getByRole("button", { name: source.cancel }));
  await screen.findByRole("button", { name: source.accountMenu });
  await act(async () => {
    rejectJapanese?.(new Error("catalog unavailable"));
  });

  fireEvent.click(screen.getByRole("button", { name: source.accountMenu }));
  await screen.findByRole("button", { name: source.cancel });
  expect((await screen.findByRole("alert")).textContent).toBe(
    "Could not load 日本語. Please try again.",
  );
});
