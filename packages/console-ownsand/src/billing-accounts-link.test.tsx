// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

const billing = () => screen.findByRole("region", { name: "Billing" }, WAIT);

describe("the inline Accounts link of the billing guidance", () => {
  test(
    "carries the class that underlines it without hover",
    async () => {
      renderConsole(SETTINGS);
      const section = await billing();
      await within(section).findByText("Active", undefined, WAIT);
      const paragraph = section.querySelector("p.muted");
      const link = within(paragraph as HTMLElement).getByRole("link");
      expect(link.classList.contains("inline-link")).toBe(true);
    },
    TEST_SETUP_MS + 10_000,
  );
});
