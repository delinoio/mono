// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Translator } from "delino-i18n";
import en from "../i18n/messages/en.json";
import de from "../i18n/messages/de.json";
import fr from "../i18n/messages/fr.json";
import { createI18n } from "delino-i18n/react";
import { toast } from "delino-ui/toast";
import registry from "../i18n/locales.json";
import { App } from "./App.tsx";
import {
  LanguageMenu,
  LanguageSelect,
  LanguageSelectionProvider,
} from "./components/language-select.tsx";
import { API_RESOURCE, AuthMode } from "./config.ts";
import { formatByteCount, formatTime, formatCredits } from "./format.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { renderConsole } from "./test-support.tsx";

const STORAGE_KEY = "delino.language";
const RECORD_KEY = `${STORAGE_KEY}.selection`;

const source = {
  "common.language": "Language",
  "language.failed": "The language could not be loaded. Try again.",
  greeting: "Hello",
};

const korean = {
  "common.language": "언어",
  "language.failed": "언어를 불러오지 못했습니다.",
  greeting: "안녕하세요",
};

async function loadTestCatalog(lang: string) {
  if (lang === "ko") return korean;
  throw new Error(`no catalog for ${lang}`);
}

async function renderMenu(load = loadTestCatalog) {
  const { I18nProvider, useI18n, loadInitialLanguage } = createI18n({
    registry: {
      sourceLang: "en",
      locales: [
        { lang: "en", label: "English" },
        { lang: "ko", label: "한국어" },
        { lang: "fr", label: "Français" },
      ],
    },
    source,
    storageKey: STORAGE_KEY,
    load,
  });
  function Harness() {
    const { lang, locales, pendingLanguage, setLanguage, t } = useI18n();
    return (
      <>
        <p>{t("greeting")}</p>
        <LanguageMenu
          lang={pendingLanguage ?? lang}
          locales={locales}
          setLanguage={setLanguage}
          label={t("common.language")}
          failedMessage={t("language.failed")}
        />
      </>
    );
  }
  const initial = await loadInitialLanguage(["en-US"]);
  render(
    <I18nProvider initial={initial}>
      <LanguageSelectionProvider>
        <Harness />
      </LanguageSelectionProvider>
    </I18nProvider>,
  );
}

async function choose(menuName: string, optionName: string) {
  await act(async () => {
    fireEvent.click(screen.getByRole("combobox", { name: menuName }));
  });
  const option = await screen.findByRole("option", { name: optionName });
  await act(async () => {
    fireEvent.click(option);
  });
}

describe("language menu", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  afterEach(() => {
    cleanup();
    localStorage.clear();
    document.documentElement.lang = "en";
    rs.restoreAllMocks();
  });

  test("switches the text without a page load and keeps the selection", async () => {
    await renderMenu();
    expect(screen.getByText("Hello")).toBeTruthy();

    await choose("Language", "한국어");

    await waitFor(() => expect(screen.getByText("안녕하세요")).toBeTruthy());
    expect(screen.queryByText("Hello")).toBeNull();
    expect(screen.getByRole("combobox", { name: "언어" })).toBeTruthy();
    expect(JSON.parse(localStorage.getItem(RECORD_KEY)!).lang).toBe("ko");
    expect(document.documentElement.lang).toBe("ko");
  });

  test("shows retry guidance once and keeps the current language when its replacement fails", async () => {
    const logged = rs.spyOn(console, "error").mockImplementation(() => {});
    const showError = rs.spyOn(toast, "error").mockImplementation(() => "");
    localStorage.setItem(
      RECORD_KEY,
      JSON.stringify({ lang: "en", generation: 1 }),
    );
    await renderMenu();

    await choose("Language", "Français");

    await waitFor(() =>
      expect(logged).toHaveBeenCalledWith(
        "language_selection_failed",
        expect.objectContaining({ lang: "fr" }),
      ),
    );
    expect(showError).toHaveBeenCalledExactlyOnceWith(
      source["language.failed"],
    );
    expect(screen.getByText("Hello")).toBeTruthy();
    expect(document.documentElement.lang).toBe("en");
    expect(JSON.parse(localStorage.getItem(RECORD_KEY)!).lang).toBe("en");
  });

  test("keeps Korean without a toast when the earlier French catalog fails", async () => {
    const showError = rs.spyOn(toast, "error").mockImplementation(() => "");
    let rejectFrench!: (error: Error) => void;
    let resolveKorean!: (messages: typeof korean) => void;
    const frenchCatalog = new Promise<typeof korean>((_resolve, reject) => {
      rejectFrench = reject;
    });
    const koreanCatalog = new Promise<typeof korean>((resolve) => {
      resolveKorean = resolve;
    });
    await renderMenu((lang) => (lang === "fr" ? frenchCatalog : koreanCatalog));

    await choose("Language", "Français");
    await choose("Language", "한국어");
    await act(async () => resolveKorean(korean));
    await act(async () =>
      rejectFrench(new Error("French catalog unavailable")),
    );

    expect(showError).not.toHaveBeenCalled();
    expect(screen.getByText("안녕하세요")).toBeTruthy();
    expect(document.documentElement.lang).toBe("ko");
    expect(JSON.parse(localStorage.getItem(RECORD_KEY)!).lang).toBe("ko");
  });

  test("lists every registered language by its native label", async () => {
    // Outside the i18n provider, the console shows the source language.
    render(
      <LanguageSelectionProvider>
        <LanguageSelect />
      </LanguageSelectionProvider>,
    );
    await act(async () => {
      fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
    });
    const options = await screen.findAllByRole("option");
    expect(options.map((option) => option.textContent)).toEqual(
      registry.locales.map((locale) => locale.label),
    );
    expect(options.map((option) => option.getAttribute("lang"))).toEqual(
      registry.locales.map((locale) => locale.lang),
    );
  });
});

describe("language menu in the app shell", () => {
  afterEach(() => {
    cleanup();
  });

  test("shows on the signed-out page", () => {
    window.history.replaceState(null, "", "/");
    render(
      <App
        config={{
          apiOrigin: API_RESOURCE,
          authMode: AuthMode.Logto,
          logto: undefined,
        }}
      />,
    );
    expect(screen.getByRole("combobox", { name: "Language" })).toBeTruthy();
  });

  test("shows in the top bar of signed-in pages", async () => {
    renderConsole("/");
    expect(
      await screen.findByRole("combobox", { name: "Language" }),
    ).toBeTruthy();
  });
});

describe("formatting for the selected language", () => {
  test("formats credits, byte counts and times with Intl", () => {
    expect(formatCredits(1_234_567_890n, new Translator("de", de, en))).toBe(
      "1.234.567,89 Credits",
    );
    expect(formatCredits(5_000n, new Translator("fr", fr, en))).toBe(
      "5 crédits",
    );
    expect(formatByteCount(1_536n, "de")).toBe("1,50 KiB");
    const time = { seconds: 0n, nanos: 0 } as Parameters<typeof formatTime>[0];
    const offset = new Intl.DateTimeFormat("ko", {
      timeZoneName: "shortOffset",
    })
      .formatToParts(new Date(0))
      .find((part) => part.type === "timeZoneName")?.value;
    expect(formatTime(time, "ko")).toBe(
      `${new Date(0).toLocaleString("ko", {
        dateStyle: "medium",
        timeStyle: "short",
      })} ${offset}`,
    );
  });
});

async function renderSignedOutConsole() {
  window.history.replaceState(null, "", "/");
  const initial = await loadInitialLanguage(["en"]);
  render(
    <I18nProvider initial={initial}>
      <App
        config={{
          apiOrigin: "http://127.0.0.1",
          authMode: AuthMode.Logto,
          logto: undefined,
        }}
      />
    </I18nProvider>,
  );
}

describe("toast landmark", () => {
  beforeEach(() => {
    localStorage.removeItem(RECORD_KEY);
  });

  afterEach(() => {
    cleanup();
    toast.dismiss();
    localStorage.removeItem(RECORD_KEY);
    document.documentElement.lang = "en";
  });

  test("uses the stored language on the first toast", async () => {
    localStorage.setItem(
      RECORD_KEY,
      JSON.stringify({ lang: "ko", generation: 1 }),
    );
    toast("Fixture notice", { duration: Infinity });
    await renderSignedOutConsole();

    const region = screen.getByRole("region", { name: "알림" });
    expect(region.contains(screen.getByText("Fixture notice"))).toBe(true);
    expect(screen.queryByRole("region", { name: "Notifications" })).toBeNull();
  });

  test("renames the existing landmark and keeps the active toast", async () => {
    await renderSignedOutConsole();
    expect(screen.queryByRole("region", { name: "Notifications" })).toBeNull();

    act(() => {
      toast("Fixture notice", { duration: Infinity });
    });
    const region = screen.getByRole("region", { name: "Notifications" });
    const notice = screen.getByText("Fixture notice");

    await choose("Language", "한국어");

    expect(await screen.findByRole("region", { name: "알림" })).toBe(region);
    expect(screen.queryByRole("region", { name: "Notifications" })).toBeNull();
    expect(screen.getByText("Fixture notice")).toBe(notice);
    expect(region.contains(notice)).toBe(true);

    act(() => {
      toast.dismiss();
    });
    await waitFor(() => {
      expect(screen.queryByRole("region", { name: "알림" })).toBeNull();
    });
  });
});
