// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import englishMessages from "../i18n/messages/en.json";
import germanMessages from "../i18n/messages/de.json";
import frenchMessages from "../i18n/messages/fr.json";
import koreanMessages from "../i18n/messages/ko.json";
import { MAX_INT32 } from "./format.ts";
import { MAX_DISK_GIB, MAX_RESOURCE_INT64 } from "./forms.ts";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MockBillingState,
} from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

const RECORD_KEY = "delino.language.selection";
const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  window.localStorage.removeItem(RECORD_KEY);
  document.documentElement.lang = "en";
});

function ChangeLanguage() {
  const { setLanguage } = useI18n();
  return (
    <button type="button" onClick={() => setLanguage("ko")}>
      Switch to Korean
    </button>
  );
}

/** Renders the console at `path` in English with a Korean switch button. */
async function renderTranslatable(path: string, transport: Transport) {
  const initial = await loadInitialLanguage(["en"]);
  renderConsole(path, {
    transport,
    wrap: (console) => (
      <I18nProvider initial={initial}>
        <ChangeLanguage />
        {console}
      </I18nProvider>
    ),
  });
}

async function openDialog(opener: string, name: string) {
  await act(async () => {
    fireEvent.click(await screen.findByRole("button", { name: opener }, WAIT));
  });
  await settle(60);
  return screen.findByRole("dialog", { name }, WAIT);
}

async function switchToKorean() {
  await act(async () => {
    fireEvent.click(
      screen.getByRole("button", { name: "Switch to Korean", hidden: true }),
    );
  });
}

/** Records each request of one method on top of `mock`. */
function recording(mock: Transport, methodName: string) {
  const requests: unknown[] = [];
  const transport: Transport = {
    ...mock,
    unary(method, ...rest) {
      if (method.name === methodName) requests.push(rest[3]);
      return mock.unary(method, ...rest);
    },
  };
  return { transport, requests };
}

async function openForm() {
  const { transport, requests } = recording(
    createMockTransport(),
    "CreateSandbox",
  );
  await renderTranslatable(`/orgs/${MOCK_IDS.acme}/sandboxes`, transport);
  const dialog = await openDialog("Create sandbox", "Create a sandbox");
  return { dialog, requests: requests as CreateSandboxRequest[] };
}

describe("sandbox create validation language", () => {
  test(
    "translates a visible validation error when the language changes and keeps the draft",
    async () => {
      const { dialog, requests } = await openForm();
      const vcpus = within(dialog).getByLabelText<HTMLInputElement>("vCPUs");
      await act(async () => {
        fireEvent.input(vcpus, { target: { value: "1.5" } });
      });
      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
      });
      await settle(60);
      expect(
        within(dialog).getByText(
          "Enter a whole number of vCPUs from 1 to 2,147,483,647.",
        ),
      ).toBeTruthy();
      expect(requests).toHaveLength(0);

      await switchToKorean();
      const translated = koreanMessages["forms.resources.vcpuRange"].replace(
        "{max}",
        new Intl.NumberFormat("ko").format(MAX_INT32),
      );
      await waitFor(
        () => expect(within(dialog).getByText(translated)).toBeTruthy(),
        WAIT,
      );
      expect(
        within(dialog).queryByText(/Enter a whole number of vCPUs/),
      ).toBeNull();
      // The draft stays and nothing was sent.
      expect(vcpus.value).toBe("1.5");
      expect(vcpus.getAttribute("aria-invalid")).toBe("true");
      expect(requests).toHaveLength(0);

      // Correcting the value submits the form.
      await act(async () => {
        fireEvent.input(vcpus, { target: { value: "2" } });
      });
      await act(async () => {
        fireEvent.submit(vcpus.closest("form")!);
      });
      await waitFor(() => expect(requests).toHaveLength(1), WAIT);
      expect(Number(requests[0]?.resources?.vcpuCount)).toBe(2);
    },
    // Setup allowance plus the longest sequence of waits: the two lookups
    // that open the form and the two waits after it. The runner must outlast
    // them so a missing element reports the lookup failure, not a timeout.
    4 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("API key and billing validation language", () => {
  test.each([
    {
      value: "",
      english:
        "Enter a name, such as the name of the program that uses the key.",
      korean: koreanMessages["apiKeys.createDialog.nameRequired"],
    },
    {
      value: "a".repeat(101),
      english: "Enter a name of at most 100 bytes.",
      korean: koreanMessages["organizations.createDialog.nameTooLong"].replace(
        "{max}",
        "100",
      ),
    },
  ])(
    "translates a visible API key name error: $english",
    async ({ value, english, korean }) => {
      const { transport, requests } = recording(
        createMockTransport(),
        "CreateApiKey",
      );
      await renderTranslatable(`/orgs/${MOCK_IDS.acme}/api-keys`, transport);
      const dialog = await openDialog("Create API key", "Create an API key");
      const name = within(dialog).getByLabelText<HTMLInputElement>("Name");
      await act(async () => {
        fireEvent.input(name, { target: { value } });
      });
      await act(async () => {
        fireEvent.submit(name.closest("form")!);
      });
      expect(within(dialog).getByText(english)).toBeTruthy();

      await switchToKorean();
      await waitFor(
        () => expect(within(dialog).getByText(korean)).toBeTruthy(),
        WAIT,
      );
      expect(within(dialog).queryByText(english)).toBeNull();
      expect(name.value).toBe(value);
      expect(requests).toHaveLength(0);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "translates a visible billing account choice error",
    async () => {
      const { transport, requests } = recording(
        createMockTransport({
          billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
        }),
        "LinkBillingAccount",
      );
      await renderTranslatable(
        `/orgs/${MOCK_IDS.acme}/settings?tab=billing`,
        transport,
      );
      const dialog = await openDialog(
        "Link a billing account",
        "Link a billing account",
      );
      await within(dialog).findAllByRole("radio", {}, WAIT);
      await act(async () => {
        fireEvent.submit(dialog.querySelector("form")!);
      });
      const english = "Choose a billing account.";
      expect(within(dialog).getByText(english)).toBeTruthy();

      await switchToKorean();
      await waitFor(
        () =>
          expect(
            within(dialog).getByText(
              koreanMessages["billing.linkDialog.chooseAccount"],
            ),
          ).toBeTruthy(),
        WAIT,
      );
      expect(within(dialog).queryByText(english)).toBeNull();
      expect(requests).toHaveLength(0);
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("sandbox create resource bound language", () => {
  const catalogs = {
    en: englishMessages,
    de: germanMessages,
    fr: frenchMessages,
  } as const;

  test.each(["en", "de", "fr"] as const)(
    "formats the resource range bounds for %s",
    async (lang) => {
      const { transport, requests } = recording(
        createMockTransport(),
        "CreateSandbox",
      );
      const initial = await loadInitialLanguage([lang]);
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport,
        wrap: (console) => (
          <I18nProvider initial={initial}>{console}</I18nProvider>
        ),
      });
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
      const dialog = await screen.findByRole(
        "dialog",
        { name: catalogs[lang]["sandboxes.createDialog.title"] },
        WAIT,
      );
      const format = new Intl.NumberFormat(lang);
      const fields = [
        {
          label: catalogs[lang]["sandboxes.createDialog.vcpus"],
          value: String(MAX_INT32 + 1),
          message: catalogs[lang]["forms.resources.vcpuRange"].replace(
            "{max}",
            format.format(MAX_INT32),
          ),
        },
        {
          label: catalogs[lang]["sandboxes.createDialog.memory"],
          value: "9007199254740992",
          message: catalogs[lang]["forms.resources.memoryRange"].replace(
            "{max}",
            format.format(MAX_RESOURCE_INT64),
          ),
        },
        {
          label: catalogs[lang]["sandboxes.createDialog.disk"],
          value: "8589934592",
          message: catalogs[lang]["forms.resources.diskRange"].replace(
            "{max}",
            format.format(MAX_DISK_GIB),
          ),
        },
      ] as const;
      for (const field of fields) {
        const input = within(dialog).getByLabelText<HTMLInputElement>(
          field.label,
        );
        await act(async () => {
          fireEvent.input(input, { target: { value: field.value } });
        });
      }
      await act(async () => {
        fireEvent.click(
          within(dialog).getByRole("button", {
            name: catalogs[lang]["common.create"],
          }),
        );
      });
      await settle(60);
      for (const field of fields) {
        expect(dialog.textContent).toContain(field.message);
      }
      expect(requests).toHaveLength(0);
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
});
