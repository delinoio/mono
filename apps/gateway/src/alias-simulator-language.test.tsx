// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import english from "../i18n/messages/en.json";
import french from "../i18n/messages/fr.json";
import japanese from "../i18n/messages/ja.json";
import { Console } from "./console";
import { LanguageProvider, loadInitialLanguage } from "./language";
import { rememberSession, type Values } from "./operations";

const catalogs: Record<string, Record<string, string>> = {
  en: english,
  fr: french,
  ja: japanese,
};

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
  window.history.replaceState(null, "", "/");
});

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  rs.restoreAllMocks();
});

/** Opens Aliases in `lang` with one alias, through mocked Gateway reads. */
async function openAliases(lang: string) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "use"] },
    },
    "alias.list": [{ Name: "alpha", Routes: [] }],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "simulate") {
      return Response.json({
        requestId: "request-1",
        resultJson: JSON.stringify({ Decision: "decision-of-alpha" }),
      });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  const initial = await loadInitialLanguage([lang]);
  render(
    <LanguageProvider initial={initial}>
      <Console />
    </LanguageProvider>,
  );
  await screen.findByRole("list", {
    name: catalogs[lang]["aliases.routesFor"].replace("{name}", "alpha"),
  });
}

const languageMenu = (lang: string) =>
  screen.getByRole<HTMLSelectElement>("combobox", {
    name: catalogs[lang]["common.language"],
  });

test.each([
  ["en", "fr"],
  ["fr", "ja"],
])(
  "the untouched simulator input follows a language change from %s to %s",
  async (initialLang, nextLang) => {
    const nextCatalog = catalogs[nextLang];
    await openAliases(initialLang);
    fireEvent.change(languageMenu(initialLang), {
      target: { value: nextLang },
    });
    fireEvent.click(
      await screen.findByRole("tab", {
        name: nextCatalog["aliases.simulatorAndCostEstimator"],
      }),
    );
    expect(
      screen.getByLabelText<HTMLTextAreaElement>(nextCatalog["common.input"])
        .value,
    ).toBe(nextCatalog["aliases.sampleInput"]);
  },
);

test("an edited simulator input stays as entered across a language change", async () => {
  await openAliases("fr");
  fireEvent.click(
    screen.getByRole("tab", {
      name: french["aliases.simulatorAndCostEstimator"],
    }),
  );
  fireEvent.change(screen.getByLabelText(french["common.input"]), {
    target: { value: "Keep this draft." },
  });
  fireEvent.change(languageMenu("fr"), { target: { value: "ja" } });
  await screen.findByRole("tab", {
    name: japanese["aliases.simulatorAndCostEstimator"],
  });
  expect(
    screen.getByLabelText<HTMLTextAreaElement>(japanese["common.input"]).value,
  ).toBe("Keep this draft.");
});

test("a language change of the untouched input removes the earlier decision", async () => {
  await openAliases("en");
  fireEvent.click(
    screen.getByRole("tab", {
      name: english["aliases.simulatorAndCostEstimator"],
    }),
  );
  fireEvent.change(screen.getByLabelText(english["aliases.virtualKeyId"]), {
    target: { value: "vk_1" },
  });
  fireEvent.change(screen.getByLabelText(english["aliases.modelAlias"]), {
    target: { value: "alpha" },
  });
  fireEvent.click(
    screen.getByRole("button", { name: english["aliases.simulateRouting"] }),
  );
  expect(
    (await screen.findAllByText(/decision-of-alpha/)).length,
  ).toBeGreaterThan(0);
  expect(screen.getByText("Request ID request-1")).toBeTruthy();

  fireEvent.change(languageMenu("en"), { target: { value: "fr" } });
  await screen.findByRole("tab", {
    name: french["aliases.simulatorAndCostEstimator"],
  });
  await waitFor(() =>
    expect(screen.queryAllByText(/decision-of-alpha/)).toEqual([]),
  );
  expect(screen.queryByText(/Request ID request-1/)).toBeNull();
  expect(
    screen.getByLabelText<HTMLTextAreaElement>(french["common.input"]).value,
  ).toBe(french["aliases.sampleInput"]);
});
