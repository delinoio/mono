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
import koreanMessages from "../i18n/messages/ko.json";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

const STORAGE_KEY = "delino.language";
const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  window.localStorage.removeItem(STORAGE_KEY);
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

async function openForm() {
  const mock = createMockTransport();
  const requests: CreateSandboxRequest[] = [];
  const transport: Transport = {
    ...mock,
    unary(method, ...rest) {
      if (method.name === "CreateSandbox") {
        requests.push(rest[3] as CreateSandboxRequest);
      }
      return mock.unary(method, ...rest);
    },
  };
  const initial = await loadInitialLanguage(["en"]);
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
    transport,
    wrap: (console) => (
      <I18nProvider initial={initial}>
        <ChangeLanguage />
        {console}
      </I18nProvider>
    ),
  });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }, WAIT),
    );
  });
  await settle(60);
  const dialog = await screen.findByRole(
    "dialog",
    { name: "Create a sandbox" },
    WAIT,
  );
  return { dialog, requests };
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
          "Enter a whole number of vCPUs from 1 to 2147483647.",
        ),
      ).toBeTruthy();
      expect(requests).toHaveLength(0);

      await act(async () => {
        fireEvent.click(
          screen.getByRole("button", {
            name: "Switch to Korean",
            hidden: true,
          }),
        );
      });
      const translated = koreanMessages["forms.resources.vcpuRange"].replace(
        "{max}",
        "2147483647",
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
