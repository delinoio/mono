// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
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
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import { useState } from "react";
import germanMessages from "../i18n/messages/de.json";
import portugueseMessages from "../i18n/messages/pt-BR.json";
import { MAX_INT32 } from "./format.ts";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

const catalogs = {
  de: germanMessages,
  "pt-BR": portugueseMessages,
} as const;

type CatalogLang = keyof typeof catalogs;

// OwnSand catalog downloads fail while the network is down. The host console
// keeps loading its own catalog in the failed translation scenario.
const unavailable = rs.hoisted(() => new Set<string>());
rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang) => {
        if (unavailable.has(lang)) throw new Error("503 Service Unavailable");
        return options.load(lang);
      },
    }),
}));

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  unavailable.clear();
  unavailable.add("ko");
  unavailable.add("ja");
});

afterEach(() => {
  cleanup();
  window.localStorage.removeItem("delino.language.selection");
  document.documentElement.lang = "en";
});

function LanguageSwitch({ target }: { target: string }) {
  const { setLanguage } = useI18n();
  const [failed, setFailed] = useState(false);
  return (
    <>
      <button
        type="button"
        onClick={() => {
          void setLanguage(target).catch(() => setFailed(true));
        }}
      >
        Choose {target}
      </button>
      {failed ? <span>language failed</span> : null}
    </>
  );
}

/** Records decoded CreateSandbox requests and rejects them locally. */
function rejectingCreate() {
  const mock = createMockTransport();
  const requests: CreateSandboxRequest[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "CreateSandbox") {
        requests.push(rest[3] as CreateSandboxRequest);
        throw new ConnectError("rejected locally", Code.InvalidArgument);
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, requests };
}

async function openDialog(lang: CatalogLang) {
  await act(async () => {
    fireEvent.click(
      await screen.findByRole(
        "button",
        { name: catalogs[lang]["sandboxes.create"] },
        WAIT,
      ),
    );
  });
  await settle(60);
  return screen.findByRole(
    "dialog",
    { name: catalogs[lang]["sandboxes.createDialog.title"] },
    WAIT,
  );
}

async function typeField(
  dialog: HTMLElement,
  lang: CatalogLang,
  label: keyof (typeof catalogs)[CatalogLang],
  value: string,
) {
  const input = within(dialog).getByLabelText<HTMLInputElement>(
    catalogs[lang][label],
  );
  await act(async () => {
    fireEvent.input(input, { target: { value } });
  });
  return input;
}

async function submitVcpu(
  dialog: HTMLElement,
  lang: CatalogLang,
  value: string,
) {
  await typeField(dialog, lang, "sandboxes.createDialog.vcpus", value);
  await act(async () => {
    fireEvent.click(
      within(dialog).getByRole("button", {
        name: catalogs[lang]["common.create"],
      }),
    );
  });
  await settle(60);
}

function vcpuError(lang: CatalogLang) {
  return catalogs[lang]["forms.resources.vcpuRange"].replace(
    "{max}",
    new Intl.NumberFormat(lang).format(MAX_INT32),
  );
}

describe("sandbox create dialog quantities follow the displayed language", () => {
  test.each([
    { lang: "de", failed: "ko" },
    { lang: "pt-BR", failed: "ja" },
  ] as const)(
    "keeps $lang separators when the $failed translation fails",
    async ({ lang, failed }) => {
      const { transport, requests } = rejectingCreate();
      const initial = await loadInitialLanguage([lang]);
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport,
        wrap: (console) => (
          <I18nProvider initial={initial}>
            <LanguageSwitch target={failed} />
            {console}
          </I18nProvider>
        ),
      });

      const checkDrafts = async (dialog: HTMLElement) => {
        const before = requests.length;
        await submitVcpu(dialog, lang, "1,234");
        expect(requests).toHaveLength(before);
        expect(within(dialog).getByText(vcpuError(lang))).toBeTruthy();
        expect(
          within(dialog)
            .getByLabelText<HTMLInputElement>(
              catalogs[lang]["sandboxes.createDialog.vcpus"],
            )
            .getAttribute("aria-invalid"),
        ).toBe("true");

        await submitVcpu(dialog, lang, "1,5");
        expect(requests).toHaveLength(before);

        await submitVcpu(dialog, lang, "12.345");
        await waitFor(() => expect(requests).toHaveLength(before + 1), WAIT);
        expect(Number(requests[before]?.resources?.vcpuCount)).toBe(12_345);

        await submitVcpu(dialog, lang, "1,000");
        await waitFor(() => expect(requests).toHaveLength(before + 2), WAIT);
        expect(Number(requests[before + 1]?.resources?.vcpuCount)).toBe(1);

        await typeField(dialog, lang, "sandboxes.createDialog.memory", "2.048");
        await typeField(dialog, lang, "sandboxes.createDialog.disk", "2.048");
        await typeField(
          dialog,
          lang,
          "sandboxes.createDialog.idleTtl",
          "1.440",
        );
        await typeField(dialog, lang, "sandboxes.createDialog.maxTtl", "24,0");
        await submitVcpu(dialog, lang, "2");
        await waitFor(() => expect(requests).toHaveLength(before + 3), WAIT);
        const next = requests[before + 2];
        expect(Number(next?.resources?.vcpuCount)).toBe(2);
        expect(next?.resources?.memoryMib).toBe(2_048n);
        expect(next?.resources?.diskGib).toBe(2_048n);
        expect(next?.idleTtl?.seconds).toBe(86_400n);
        expect(next?.maxTtl?.seconds).toBe(86_400n);
      };

      let dialog = await openDialog(lang);
      await checkDrafts(dialog);

      await act(async () => {
        fireEvent.click(
          within(dialog).getByRole("button", {
            name: catalogs[lang]["common.cancel"],
          }),
        );
      });
      await settle(60);
      expect(
        screen.queryByRole("dialog", {
          name: catalogs[lang]["sandboxes.createDialog.title"],
        }),
      ).toBeNull();

      // The host console switches the document language after its own catalog
      // loads. OwnSand keeps its displayed text because its download fails.
      await act(async () => {
        fireEvent.click(
          screen.getByRole("button", { name: `Choose ${failed}` }),
        );
      });
      await waitFor(
        () => expect(screen.getByText("language failed")).toBeTruthy(),
        WAIT,
      );
      document.documentElement.lang = failed;

      dialog = await openDialog(lang);
      expect(document.documentElement.lang).toBe(failed);
      await checkDrafts(dialog);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );
});
