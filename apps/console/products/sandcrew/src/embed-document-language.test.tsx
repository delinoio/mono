// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import type { ReactNode } from "react";
import de from "../i18n/messages/de.json";
import fr from "../i18n/messages/fr.json";
import ko from "../i18n/messages/ko.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { useI18n } from "./i18n.ts";
import SandCrew from "./embed.tsx";

const catalogs: Readonly<Record<string, typeof de>> = {
  de,
  fr,
  ko,
  "zh-Hans": zhHans,
};

const state = rs.hoisted(() => ({
  counts: new Map<string, number>(),
  pending: [] as Promise<unknown>[],
  gate: undefined as Promise<void> | undefined,
}));

rs.mock("./App.tsx", () => ({
  OrgPage: function OrgPageStub() {
    const { t } = useI18n();
    return <h1>{t("notFound.title")}</h1>;
  },
}));
rs.mock("./components/shell.tsx", () => ({
  OrgShell: ({ children }: { children: ReactNode }) => <main>{children}</main>,
}));

rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: (lang) => {
        const count = (state.counts.get(lang) ?? 0) + 1;
        state.counts.set(lang, count);
        const promise = (async () => {
          if (count > 1 && state.gate) await state.gate;
          return catalogs[lang] ?? options.load(lang);
        })();
        state.pending.push(promise);
        return promise;
      },
    }),
}));

beforeEach(() => {
  localStorage.clear();
  document.documentElement.lang = "en";
  window.history.replaceState(null, "", "/orgs/acme/sandcrew/sessions/new");
  state.counts.clear();
  state.pending.length = 0;
  state.gate = undefined;
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
});

function embed(language: string, onReset: () => void) {
  return (
    <SandCrew
      organizationPath="/orgs/acme"
      organizationId="studio"
      userId="alice"
      lang={language}
      token={async () => "token"}
      onSignOut={async () => {}}
      onReset={onReset}
    />
  );
}

for (const previous of ["de", "ko", "zh-Hans", "fr"] as const) {
  test(`restores the document language when switching from ${previous} to English`, async () => {
    localStorage.setItem(
      "delino.language.selection",
      JSON.stringify({ lang: previous, generation: 1 }),
    );
    const view = render(embed(previous, rs.fn()));
    expect(
      await screen.findByRole("heading", {
        name: catalogs[previous]["notFound.title"],
      }),
    ).toBeTruthy();
    expect(document.documentElement.lang).toBe(previous);

    let releaseGate!: () => void;
    state.gate = new Promise<void>((resolve) => {
      releaseGate = resolve;
    });

    // The Console shell passes a new reset callback when the host language
    // selection is pending, before it passes the new English language.
    view.rerender(embed(previous, rs.fn()));
    view.rerender(embed("en", rs.fn()));

    expect(
      await screen.findByRole("heading", { name: "Page not found" }),
    ).toBeTruthy();
    await waitFor(() => expect(document.documentElement.lang).toBe("en"));

    releaseGate();
    await act(async () => {
      await Promise.all(state.pending);
      for (let turn = 0; turn < 5; turn += 1) await Promise.resolve();
    });

    expect(
      screen.getByRole("heading", { name: "Page not found" }),
    ).toBeTruthy();
    expect(document.documentElement.lang).toBe("en");
  });
}
